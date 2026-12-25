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

        // 1. Scan /sys/class/hwmon/hwmon* for temperatures and power*_average / power*_input
        if let Ok(entries) = fs::read_dir("/sys/class/hwmon") {
            let mut dirs: Vec<PathBuf> = entries
                .filter_map(|e| e.ok())
                .map(|e| e.path())
                .collect();
            dirs.sort();

            let mut name_counts: HashMap<String, usize> = HashMap::new();
            for dir in dirs {
                let chip = read_trimmed(&dir.join("name")).unwrap_or_else(|| "hwmon".to_string());
                let idx = name_counts.entry(chip.clone()).or_insert(0);
                let chip_instance = *idx;
                *idx += 1;

                // Temperatures (temp1..temp16)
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

                    // Keep the primary temperature per chip to avoid noisy per-core bloat on 64-core CPUs,
                    // while retaining named summary channels (Tctl, Package, Composite, edge, junction).
                    if !should_include_temp(&chip, n, raw_label.as_deref()) {
                        continue;
                    }

                    let (key, label) = format_sensor_identity(&chip, chip_instance, raw_label.as_deref(), n, "temp");
                    let prio = cpu_temp_match_priority(&chip, raw_label.as_deref());
                    if prio > cpu_temp_priority {
                        cpu_temp_priority = prio;
                        cpu_temp_c = Some(c);
                    }

                    if temps.len() < 32 {
                        temps.push(SensorTempReading { key, label, value_c: c });
                    }
                }

                // Powers (power1..power8: average preferred over input)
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
                    let raw_label = read_trimmed(&dir.join(format!("power{n}_label")));
                    let (key, label) = format_sensor_identity(&chip, chip_instance, raw_label.as_deref(), n, "power");
                    if powers.len() < 16 {
                        powers.push(SensorPowerReading { key, label, value_w: w });
                    }
                }
            }
        }

        // Fallback thermal_zone if hwmon yielded zero temperatures
        if temps.is_empty() {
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

                    if temps.len() < 32 {
                        temps.push(SensorTempReading {
                            key: sanitize_key(&ztype),
                            label: ztype,
                            value_c: c,
                        });
                    }
                }

                if cpu_temp_c.is_none() {
                    cpu_temp_c = matched_soc_temp.or(fallback_max_temp);
                }
            }
        }

        // 2. Intel/AMD RAPL CPU package power from /sys/class/powercap/intel-rapl:*
        for p in self.sample_rapl_powers() {
            if powers.len() < 16 {
                powers.push(p);
            }
        }

        // 3. Battery discharge power from /sys/class/power_supply/*/power_now (laptops / UPS)
        if powers.is_empty() {
            if let Ok(entries) = fs::read_dir("/sys/class/power_supply") {
                for e in entries.filter_map(|e| e.ok()) {
                    let status = read_trimmed(&e.path().join("status")).unwrap_or_default();
                    if !status.eq_ignore_ascii_case("Discharging") {
                        continue;
                    }
                    if let Some(uw) = read_trimmed(&e.path().join("power_now")).and_then(|s| s.parse::<f64>().ok()) {
                        let w = round2(uw / 1_000_000.0);
                        if w > 0.0 && w < 10_000.0 {
                            let name = e.file_name().to_string_lossy().to_string();
                            powers.push(SensorPowerReading {
                                key: sanitize_key(&format!("battery_{name}")),
                                label: format!("Battery ({name})"),
                                value_w: w,
                            });
                        }
                    }
                }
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

fn should_include_temp(chip: &str, idx: usize, label: Option<&str>) -> bool {
    match chip {
        // On NVMe drives, temp1 (Composite) is the canonical drive temperature; skip extra sensor duplicates
        "nvme" => idx == 1,
        // On coretemp, keep Package id * (skip per-core lines if many)
        "coretemp" => match label {
            Some(l) => l.to_ascii_lowercase().contains("package") || idx == 1,
            None => idx == 1,
        },
        // On k10temp, keep Tctl / Tdie / Tccd1
        "k10temp" | "zenpower" => match label {
            Some(l) => {
                let low = l.to_ascii_lowercase();
                low.contains("tctl") || low.contains("tdie") || idx == 1
            }
            None => idx == 1,
        },
        // On amdgpu, keep edge / junction
        "amdgpu" => match label {
            Some(l) => {
                let low = l.to_ascii_lowercase();
                low == "edge" || low == "junction"
            }
            None => idx == 1,
        },
        _ => idx == 1,
    }
}

fn cpu_temp_match_priority(chip: &str, label: Option<&str>) -> u8 {
    let l = label.unwrap_or("").to_ascii_lowercase();
    match chip {
        "k10temp" | "zenpower" => {
            if l.contains("tdie") {
                100
            } else if l.contains("tctl") {
                95
            } else {
                80
            }
        }
        "coretemp" => {
            if l.contains("package") {
                100
            } else {
                75
            }
        }
        "cpu_thermal" | "soc_thermal" | "x86_pkg_temp" => 90,
        _ => 0,
    }
}

fn format_sensor_identity(
    chip: &str,
    instance: usize,
    raw_label: Option<&str>,
    idx: usize,
    kind: &str,
) -> (String, String) {
    let suffix = if instance > 0 {
        format!("{chip}{instance}")
    } else {
        chip.to_string()
    };
    let clean_label = raw_label
        .map(|s| s.trim())
        .filter(|s| !s.is_empty());

    let label = match (chip, clean_label) {
        ("k10temp" | "zenpower", Some(l)) => format!("CPU {l}"),
        ("coretemp", Some(l)) => format!("CPU {l}"),
        ("nvme", _) => format!("NVMe {instance}"),
        ("amdgpu", Some(l)) => format!("GPU {l}"),
        ("amdgpu", None) => format!("GPU {kind}{idx}"),
        (_, Some(l)) => format!("{suffix} {l}"),
        (_, None) => suffix.clone(),
    };
    let key = match clean_label {
        Some(l) => sanitize_key(&format!("{suffix}_{l}")),
        None => sanitize_key(&format!("{suffix}_{kind}{idx}")),
    };
    (key, label)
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
}
