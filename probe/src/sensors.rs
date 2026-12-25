use serde::Serialize;
use std::collections::HashMap;
use std::fs;
use std::path::{Path, PathBuf};
use std::time::Instant;

#[derive(Debug, Clone, Serialize)]
pub struct SensorTempReading {
    pub key: String,
    pub label: String,
    pub value_c: f64,
}

#[derive(Debug, Clone, Serialize)]
pub struct SensorPowerReading {
    pub key: String,
    pub label: String,
    pub value_w: f64,
}

#[derive(Debug, Clone, Serialize)]
pub struct SensorSnapshot {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub cpu_temp_c: Option<f64>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub power_total_w: Option<f64>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub temps: Vec<SensorTempReading>,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    pub powers: Vec<SensorPowerReading>,
}

struct RaplPrev {
    energy_uj: u64,
    at: Instant,
}

pub struct SensorSampler {
    rapl_prev: HashMap<String, RaplPrev>,
}

impl SensorSampler {
    pub fn new() -> Self {
        let mut s = Self {
            rapl_prev: HashMap::new(),
        };
        // Prime RAPL baselines so the first regular sample has a real ΔE/Δt wattage.
        let _ = s.sample_rapl_powers();
        s
    }

    pub fn sample(&mut self) -> Option<SensorSnapshot> {
        let mut temps: Vec<SensorTempReading> = Vec::new();
        let mut powers: Vec<SensorPowerReading> = Vec::new();
        let mut cpu_temp_c: Option<f64> = None;
        let mut cpu_temp_priority: u8 = 0;

        // 1. Scan /sys/class/hwmon/hwmon* for CPU & GPU temperatures and powers only.
        if let Ok(entries) = fs::read_dir("/sys/class/hwmon") {
            let mut dirs: Vec<PathBuf> = entries
                .filter_map(|e| e.ok())
                .map(|e| e.path())
                .collect();
            dirs.sort();

            let mut cpu_count: usize = 0;
            let mut gpu_count: usize = 0;

            for dir in dirs {
                let chip = read_trimmed(&dir.join("name")).unwrap_or_default();
                let is_cpu = is_cpu_hwmon_chip(&chip);
                let is_gpu = is_gpu_hwmon_chip(&chip);
                if !is_cpu && !is_gpu {
                    continue;
                }

                let inst = if is_cpu {
                    let i = cpu_count;
                    cpu_count += 1;
                    i
                } else {
                    let i = gpu_count;
                    gpu_count += 1;
                    i
                };

                // Pick a single canonical temperature per CPU/GPU chip.
                let mut best_temp: Option<(u8, f64)> = None;
                for n in 1..=16 {
                    let input_path = dir.join(format!("temp{n}_input"));
                    let Some(raw) = read_trimmed(&input_path) else {
                        continue;
                    };
                    let Ok(milli) = raw.parse::<f64>() else {
                        continue;
                    };
                    let c = round1(milli / 1000.0);
                    if !(-50.0..200.0).contains(&c) {
                        continue;
                    }
                    let raw_label = read_trimmed(&dir.join(format!("temp{n}_label")));
                    let prio = if is_cpu {
                        cpu_temp_channel_priority(&chip, n, raw_label.as_deref())
                    } else {
                        gpu_temp_channel_priority(n, raw_label.as_deref())
                    };
                    if prio > 0 && best_temp.map_or(true, |(best_p, _)| prio > best_p) {
                        best_temp = Some((prio, c));
                    }
                }

                if let Some((prio, c)) = best_temp {
                    let (key, label) = if is_cpu {
                        if prio > cpu_temp_priority {
                            cpu_temp_priority = prio;
                            cpu_temp_c = Some(c);
                        }
                        if inst > 0 {
                            (format!("cpu{inst}"), format!("CPU {inst}"))
                        } else {
                            ("cpu".to_string(), "CPU".to_string())
                        }
                    } else if inst > 0 {
                        (format!("gpu{inst}"), format!("GPU {inst}"))
                    } else {
                        ("gpu".to_string(), "GPU".to_string())
                    };
                    if temps.len() < 32 {
                        temps.push(SensorTempReading { key, label, value_c: c });
                    }
                }

                // Pick a single canonical power reading per CPU/GPU hwmon chip (average preferred over input).
                for n in 1..=8 {
                    let raw = read_trimmed(&dir.join(format!("power{n}_average")))
                        .or_else(|| read_trimmed(&dir.join(format!("power{n}_input"))));
                    let Some(raw) = raw else {
                        continue;
                    };
                    let Ok(uw) = raw.parse::<f64>() else {
                        continue;
                    };
                    let w = round2(uw / 1_000_000.0);
                    if !(0.0..100_000.0).contains(&w) {
                        continue;
                    }
                    let (key, label) = if is_cpu {
                        if inst > 0 {
                            (format!("cpu{inst}_power"), format!("CPU {inst}"))
                        } else {
                            ("cpu_power".to_string(), "CPU".to_string())
                        }
                    } else if inst > 0 {
                        (format!("gpu{inst}_power"), format!("GPU {inst}"))
                    } else {
                        ("gpu_power".to_string(), "GPU".to_string())
                    };
                    if powers.len() < 16 {
                        powers.push(SensorPowerReading { key, label, value_w: w });
                    }
                    break;
                }
            }
        }

        // Fallback thermal_zone for ARM/embedded boards (e.g. OpenWrt routers) where hwmon has no CPU sensor.
        if cpu_temp_c.is_none() {
            if let Ok(entries) = fs::read_dir("/sys/class/thermal") {
                let mut zones: Vec<(String, PathBuf)> = entries
                    .filter_map(|e| e.ok())
                    .filter_map(|e| {
                        let fname = e.file_name().into_string().ok()?;
                        if fname.starts_with("thermal_zone") {
                            Some((fname, e.path()))
                        } else {
                            None
                        }
                    })
                    .collect();
                zones.sort_by(|a, b| a.0.cmp(&b.0));

                let mut matched_soc_temp: Option<f64> = None;
                let mut fallback_max_temp: Option<f64> = None;

                for (fname, path) in zones {
                    let Some(raw) = read_trimmed(&path.join("temp")) else {
                        continue;
                    };
                    let Some(c) = parse_thermal_zone_temp(&raw) else {
                        continue;
                    };
                    let ztype = read_trimmed(&path.join("type")).unwrap_or_else(|| fname.clone());
                    let ztype_low = ztype.to_ascii_lowercase();
                    if ztype_low.contains("cpu")
                        || ztype_low.contains("pkg")
                        || ztype_low.contains("x86_pkg")
                        || ztype_low.contains("tsens")
                        || ztype_low.contains("soc")
                    {
                        matched_soc_temp = Some(matched_soc_temp.map_or(c, |prev| prev.max(c)));
                    }
                    fallback_max_temp = Some(fallback_max_temp.map_or(c, |prev| prev.max(c)));
                }

                if let Some(c) = matched_soc_temp.or(fallback_max_temp) {
                    cpu_temp_c = Some(c);
                    if temps.len() < 32 {
                        temps.push(SensorTempReading {
                            key: "cpu".to_string(),
                            label: "CPU".to_string(),
                            value_c: c,
                        });
                    }
                }
            }
        }

        // 2. Intel/AMD RAPL CPU package power from /sys/class/powercap/intel-rapl:*
        for p in self.sample_rapl_powers() {
            if powers.len() < 16 {
                powers.push(p);
            }
        }

        if temps.is_empty() && powers.is_empty() {
            return None;
        }

        let power_total_w = if powers.is_empty() {
            None
        } else {
            Some(round2(powers.iter().map(|p| p.value_w).sum()))
        };

        Some(SensorSnapshot {
            cpu_temp_c,
            power_total_w,
            temps,
            powers,
        })
    }

    fn sample_rapl_powers(&mut self) -> Vec<SensorPowerReading> {
        let mut out = Vec::new();
        let Ok(entries) = fs::read_dir("/sys/class/powercap") else {
            return out;
        };
        let now = Instant::now();
        let mut dirs: Vec<PathBuf> = entries.filter_map(|e| e.ok()).map(|e| e.path()).collect();
        dirs.sort();

        for dir in dirs {
            let fname = dir.file_name().unwrap_or_default().to_string_lossy().to_string();
            // Only top-level package domains (e.g., `intel-rapl:0`, `intel-rapl:1`), skipping sub-domains (`intel-rapl:0:0`)
            if !fname.starts_with("intel-rapl:") || fname.matches(':').count() != 1 {
                continue;
            }
            let Some(energy_uj) = read_trimmed(&dir.join("energy_uj")).and_then(|s| s.parse::<u64>().ok()) else {
                continue;
            };
            let max_range = read_trimmed(&dir.join("max_energy_range_uj"))
                .and_then(|s| s.parse::<u64>().ok())
                .unwrap_or(0);
            let domain_name = read_trimmed(&dir.join("name")).unwrap_or_else(|| fname.clone());

            if let Some(prev) = self.rapl_prev.get(&fname) {
                let dt = now.duration_since(prev.at).as_secs_f64();
                if dt > 0.1 {
                    let delta_uj = if energy_uj >= prev.energy_uj {
                        energy_uj - prev.energy_uj
                    } else if max_range > prev.energy_uj {
                        (max_range - prev.energy_uj).saturating_add(energy_uj)
                    } else {
                        0
                    };
                    let watts = round2((delta_uj as f64 / 1_000_000.0) / dt);
                    if (0.0..10_000.0).contains(&watts) {
                        out.push(SensorPowerReading {
                            key: sanitize_key(&format!("rapl_{domain_name}")),
                            label: format!("CPU ({domain_name})"),
                            value_w: watts,
                        });
                    }
                }
            }
            self.rapl_prev.insert(fname, RaplPrev { energy_uj, at: now });
        }
        out
    }
}

pub(crate) fn is_cpu_hwmon_chip(chip: &str) -> bool {
    matches!(
        chip,
        "k10temp" | "zenpower" | "coretemp" | "cpu_thermal" | "soc_thermal" | "x86_pkg_temp"
    )
}

pub(crate) fn is_gpu_hwmon_chip(chip: &str) -> bool {
    matches!(chip, "amdgpu" | "nouveau" | "xe" | "i915")
}

pub(crate) fn cpu_temp_channel_priority(chip: &str, idx: usize, label: Option<&str>) -> u8 {
    let l = label.unwrap_or("").trim().to_ascii_lowercase();
    match chip {
        "k10temp" | "zenpower" => {
            if l.contains("tdie") {
                100
            } else if l.contains("tctl") {
                95
            } else if idx == 1 {
                80
            } else {
                0
            }
        }
        "coretemp" => {
            if l.contains("package") {
                100
            } else if idx == 1 {
                75
            } else {
                0
            }
        }
        "cpu_thermal" | "soc_thermal" | "x86_pkg_temp" => {
            if idx == 1 {
                90
            } else {
                0
            }
        }
        _ => 0,
    }
}

pub(crate) fn gpu_temp_channel_priority(idx: usize, label: Option<&str>) -> u8 {
    match label.map(|l| l.trim().to_ascii_lowercase()).as_deref() {
        Some("edge") => 100,
        Some("junction") | Some("hotspot") => 80,
        Some("mem") | Some("memory") => 40,
        Some(_) => 60,
        None if idx == 1 => 90,
        None => 50,
    }
}

fn sanitize_key(raw: &str) -> String {
    let mut out = String::with_capacity(raw.len());
    let mut prev_underscore = false;
    for ch in raw.chars() {
        if ch.is_ascii_alphanumeric() {
            out.push(ch.to_ascii_lowercase());
            prev_underscore = false;
        } else if !prev_underscore && !out.is_empty() {
            out.push('_');
            prev_underscore = true;
        }
    }
    out.trim_matches('_').chars().take(48).collect()
}

fn read_trimmed(path: &Path) -> Option<String> {
    fs::read_to_string(path).ok().map(|s| s.trim().to_string())
}

pub(crate) fn parse_thermal_zone_temp(raw: &str) -> Option<f64> {
    let val = raw.trim().parse::<f64>().ok()?;
    let c = if val.abs() > 1000.0 {
        val / 1000.0
    } else {
        val
    };
    let c = round1(c);
    if (-50.0..200.0).contains(&c) {
        Some(c)
    } else {
        None
    }
}

fn round1(v: f64) -> f64 {
    (v * 10.0).round() / 10.0
}

fn round2(v: f64) -> f64 {
    (v * 100.0).round() / 100.0
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn thermal_zone_parser_handles_millidegrees_and_whole_degrees() {
        assert_eq!(parse_thermal_zone_temp("55000"), Some(55.0));
        assert_eq!(parse_thermal_zone_temp("55"), Some(55.0));
        assert_eq!(parse_thermal_zone_temp("56.4"), Some(56.4));
        assert_eq!(parse_thermal_zone_temp("999000"), None);
    }

    #[test]
    fn whitelists_cpu_and_gpu_sensors_only() {
        assert!(is_cpu_hwmon_chip("k10temp"));
        assert!(is_cpu_hwmon_chip("coretemp"));
        assert!(is_gpu_hwmon_chip("amdgpu"));
        assert!(!is_cpu_hwmon_chip("nvme") && !is_gpu_hwmon_chip("nvme"));
        assert!(!is_cpu_hwmon_chip("iwlwifi_1") && !is_gpu_hwmon_chip("iwlwifi_1"));

        assert!(
            gpu_temp_channel_priority(1, Some("edge"))
                > gpu_temp_channel_priority(2, Some("junction"))
        );
        assert!(
            gpu_temp_channel_priority(2, Some("junction"))
                > gpu_temp_channel_priority(3, Some("mem"))
        );
        assert!(
            cpu_temp_channel_priority("k10temp", 1, Some("Tctl"))
                > cpu_temp_channel_priority("k10temp", 3, Some("Tccd1"))
        );
    }
}
