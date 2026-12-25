use serde::Serialize;
use std::fs;

#[derive(Debug, Clone, Serialize)]
pub struct ReportSystem {
    pub hostname: String,
    pub os_distro: String,
    pub kernel_version: String,
    pub arch: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub virtualization: String,
    pub cpu_model: String,
    pub cpu_cores: usize,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub gpu_model: String,
    pub mem_total_bytes: u64,
}

#[derive(Debug, Clone, Serialize)]
pub struct ReportCPU {
    pub usage_pct: f64,
    pub load_1: f64,
    pub load_5: f64,
    pub load_15: f64,
}

#[derive(Debug, Clone, Serialize)]
pub struct ReportMemory {
    pub total_bytes: u64,
    pub used_bytes: u64,
}

#[derive(Debug, Clone, Copy, Default)]
struct CpuTimes {
    total: u64,
    idle: u64,
}

pub struct CpuSampler {
    prev: Option<CpuTimes>,
}

impl CpuSampler {
    pub fn new() -> Self {
        Self {
            prev: read_cpu_times(),
        }
    }

    pub fn sample(&mut self) -> ReportCPU {
        let cur = read_cpu_times();
        let usage_pct = match (self.prev, cur) {
            (Some(p), Some(c)) => {
                let total_d = c.total.saturating_sub(p.total);
                let idle_d = c.idle.saturating_sub(p.idle);
                if total_d > 0 {
                    let busy = total_d.saturating_sub(idle_d) as f64;
                    ((busy / total_d as f64) * 100.0).clamp(0.0, 100.0)
                } else {
                    0.0
                }
            }
            _ => 0.0,
        };
        if cur.is_some() {
            self.prev = cur;
        }
        let (load_1, load_5, load_15) = read_loadavg();
        ReportCPU {
            usage_pct: (usage_pct * 100.0).round() / 100.0,
            load_1,
            load_5,
            load_15,
        }
    }
}

fn read_cpu_times() -> Option<CpuTimes> {
    let content = fs::read_to_string("/proc/stat").ok()?;
    let line = content.lines().next()?;
    let mut parts = line.split_whitespace();
    if parts.next()? != "cpu" {
        return None;
    }
    let vals: Vec<u64> = parts.filter_map(|s| s.parse::<u64>().ok()).collect();
    if vals.len() < 4 {
        return None;
    }
    // user, nice, system, idle, iowait, irq, softirq, steal
    let idle = vals[3].saturating_add(*vals.get(4).unwrap_or(&0));
    let total: u64 = vals.iter().take(8).copied().sum();
    Some(CpuTimes { total, idle })
}

fn read_loadavg() -> (f64, f64, f64) {
    let content = match fs::read_to_string("/proc/loadavg") {
        Ok(c) => c,
        Err(_) => return (0.0, 0.0, 0.0),
    };
    let mut parts = content.split_whitespace();
    let l1 = parts.next().and_then(|s| s.parse::<f64>().ok()).unwrap_or(0.0);
    let l5 = parts.next().and_then(|s| s.parse::<f64>().ok()).unwrap_or(0.0);
    let l15 = parts.next().and_then(|s| s.parse::<f64>().ok()).unwrap_or(0.0);
    (l1, l5, l15)
}

pub fn read_uptime_seconds() -> u64 {
    let content = match fs::read_to_string("/proc/uptime") {
        Ok(c) => c,
        Err(_) => return 0,
    };
    content
        .split_whitespace()
        .next()
        .and_then(|s| s.parse::<f64>().ok())
        .map(|v| v.max(0.0) as u64)
        .unwrap_or(0)
}

/// Reads strictly physical RAM (no Swap), matching Linux `free` semantics:
/// `used = MemTotal - MemAvailable`.
pub fn read_physical_memory() -> ReportMemory {
    let content = match fs::read_to_string("/proc/meminfo") {
        Ok(c) => c,
        Err(_) => {
            return ReportMemory {
                total_bytes: 0,
                used_bytes: 0,
            }
        }
    };
    parse_meminfo(&content)
}

pub(crate) fn parse_meminfo(content: &str) -> ReportMemory {
    let mut total_kb: u64 = 0;
    let mut avail_kb: Option<u64> = None;
    let mut free_kb: u64 = 0;
    let mut buffers_kb: u64 = 0;
    let mut cached_kb: u64 = 0;

    for line in content.lines() {
        let mut parts = line.split_whitespace();
        let key = match parts.next() {
            Some(k) => k,
            None => continue,
        };
        let val = match parts.next().and_then(|v| v.parse::<u64>().ok()) {
            Some(v) => v,
            None => continue,
        };
        match key {
            "MemTotal:" => total_kb = val,
            "MemAvailable:" => avail_kb = Some(val),
            "MemFree:" => free_kb = val,
            "Buffers:" => buffers_kb = val,
            "Cached:" => cached_kb = val,
            _ => {}
        }
    }

    let available = avail_kb.unwrap_or_else(|| free_kb.saturating_add(buffers_kb).saturating_add(cached_kb));
    let used_kb = total_kb.saturating_sub(available);
    ReportMemory {
        total_bytes: total_kb.saturating_mul(1024),
        used_bytes: used_kb.saturating_mul(1024),
    }
}

pub fn collect_system_info() -> ReportSystem {
    let hostname = fs::read_to_string("/proc/sys/kernel/hostname")
        .or_else(|_| fs::read_to_string("/etc/hostname"))
        .map(|s| s.trim().to_string())
        .unwrap_or_else(|_| "unknown".to_string());

    let os_distro = read_os_distro();
    let kernel_version = fs::read_to_string("/proc/sys/kernel/osrelease")
        .map(|s| s.trim().to_string())
        .unwrap_or_default();
    let arch = std::env::consts::ARCH.to_string();
    let virtualization = read_virtualization();
    let (cpu_model, cpu_cores) = read_cpu_info();
    let gpu_model = read_gpu_model();
    let mem = read_physical_memory();

    ReportSystem {
        hostname,
        os_distro,
        kernel_version,
        arch,
        virtualization,
        cpu_model,
        cpu_cores,
        gpu_model,
        mem_total_bytes: mem.total_bytes,
    }
}

/// Detects VM or container virtualization without external commands; returns empty string on bare metal.
fn read_virtualization() -> String {
    // 1. Containers & WSL
    if std::path::Path::new("/.dockerenv").exists() {
        return "Docker".to_string();
    }
    if std::path::Path::new("/run/.containerenv").exists() {
        return "Podman".to_string();
    }
    if let Ok(ver) = fs::read_to_string("/proc/version") {
        let low = ver.to_ascii_lowercase();
        if low.contains("microsoft") || low.contains("wsl") {
            return "WSL".to_string();
        }
    }
    if let Ok(cg) = fs::read_to_string("/proc/1/cgroup") {
        let low = cg.to_ascii_lowercase();
        if low.contains("lxc") {
            return "LXC".to_string();
        }
        if low.contains("docker") {
            return "Docker".to_string();
        }
        if low.contains("kubepods") {
            return "Kubernetes".to_string();
        }
    }
    if let Ok(env1) = fs::read("/proc/1/environ") {
        let s = String::from_utf8_lossy(&env1).to_ascii_lowercase();
        if s.contains("container=lxc") {
            return "LXC".to_string();
        }
        if s.contains("container=podman") {
            return "Podman".to_string();
        }
        if s.contains("container=docker") {
            return "Docker".to_string();
        }
    }
    if std::path::Path::new("/proc/user_beancounters").exists()
        && !std::path::Path::new("/proc/bc").exists()
    {
        return "OpenVZ".to_string();
    }

    // 2. Hypervisor / VM detection
    if let Ok(ht) = fs::read_to_string("/sys/hypervisor/type") {
        if ht.trim().eq_ignore_ascii_case("xen") {
            return "Xen".to_string();
        }
    }

    let dmi = [
        "/sys/class/dmi/id/product_name",
        "/sys/class/dmi/id/sys_vendor",
        "/sys/class/dmi/id/bios_vendor",
    ]
    .iter()
    .filter_map(|p| fs::read_to_string(p).ok())
    .collect::<Vec<_>>()
    .join(" ");

    let has_hypervisor_flag = fs::read_to_string("/proc/cpuinfo")
        .map(|s| {
            s.lines()
                .find(|l| l.starts_with("flags") || l.starts_with("Features"))
                .map(|l| l.split_whitespace().any(|tok| tok == "hypervisor"))
                .unwrap_or(false)
        })
        .unwrap_or(false);

    classify_vm_from_dmi(&dmi, has_hypervisor_flag)
}

pub(crate) fn classify_vm_from_dmi(dmi: &str, has_hypervisor_flag: bool) -> String {
    let low = dmi.to_ascii_lowercase();
    if low.contains("vmware") {
        return "VMware".to_string();
    }
    if low.contains("virtualbox") || low.contains("innotek") {
        return "VirtualBox".to_string();
    }
    if low.contains("parallels") {
        return "Parallels".to_string();
    }
    if low.contains("bhyve") {
        return "bhyve".to_string();
    }
    if low.contains("xen") {
        return "Xen".to_string();
    }
    if low.contains("virtual machine") && low.contains("microsoft") {
        return "Hyper-V".to_string();
    }
    if low.contains("kvm")
        || low.contains("qemu")
        || low.contains("bochs")
        || low.contains("openstack")
        || low.contains("google compute engine")
        || low.contains("amazon ec2")
        || low.contains("alibaba cloud")
        || low.contains("tencent cloud")
    {
        return "KVM".to_string();
    }
    if has_hypervisor_flag {
        return "VM".to_string();
    }
    String::new()
}

/// Detects physical GPU model(s) on Linux without spawning external processes (`lspci`).
/// Order: NVIDIA `/proc/driver/nvidia/gpus/*/information` -> DRM/PCI display devices + `pci.ids`.
fn read_gpu_model() -> String {
    let mut gpus: Vec<String> = Vec::new();

    // 1. NVIDIA proprietary driver exposes exact official model name
    if let Ok(entries) = fs::read_dir("/proc/driver/nvidia/gpus") {
        let mut paths: Vec<_> = entries.filter_map(|e| e.ok()).map(|e| e.path()).collect();
        paths.sort();
        for p in paths {
            if let Ok(text) = fs::read_to_string(p.join("information")) {
                for line in text.lines() {
                    if let Some(rest) = line.strip_prefix("Model:") {
                        let m = rest.trim();
                        if !m.is_empty() && !gpus.iter().any(|x| x == m) {
                            gpus.push(m.to_string());
                        }
                    }
                }
            }
        }
    }
    if !gpus.is_empty() {
        return gpus.join(" / ");
    }

    // 2. Scan /sys/class/drm/card[0-9]*/device (and fallback /sys/bus/pci/devices for headless compute GPUs)
    let mut pci_pairs: Vec<(String, String)> = Vec::new();
    let mut seen_slots: Vec<String> = Vec::new();

    if let Ok(entries) = fs::read_dir("/sys/class/drm") {
        let mut names: Vec<String> = entries
            .filter_map(|e| e.ok())
            .filter_map(|e| e.file_name().into_string().ok())
            .filter(|n| n.starts_with("card") && !n.contains('-'))
            .collect();
        names.sort();

        for name in names {
            let dev_dir = std::path::Path::new("/sys/class/drm").join(&name).join("device");
            collect_pci_gpu_from_dir(&dev_dir, &mut seen_slots, &mut pci_pairs);
        }
    }

    if pci_pairs.is_empty() {
        if let Ok(entries) = fs::read_dir("/sys/bus/pci/devices") {
            let mut dirs: Vec<_> = entries.filter_map(|e| e.ok()).map(|e| e.path()).collect();
            dirs.sort();
            for dir in dirs {
                let class_hex = fs::read_to_string(dir.join("class"))
                    .map(|s| s.trim().to_ascii_lowercase())
                    .unwrap_or_default();
                // 0x0300xx = VGA compatible, 0x0302xx = 3D controller (headless datacenter GPUs)
                if class_hex.starts_with("0x0300") || class_hex.starts_with("0x0302") {
                    collect_pci_gpu_from_dir(&dir, &mut seen_slots, &mut pci_pairs);
                }
            }
        }
    }

    if pci_pairs.is_empty() {
        return String::new();
    }

    let pci_ids_text = load_pci_ids();
    for (vendor, device) in pci_pairs {
        let name = resolve_gpu_name(&vendor, &device, pci_ids_text.as_deref());
        if !name.is_empty() && !gpus.iter().any(|x| x == &name) {
            gpus.push(name);
        }
    }
    gpus.join(" / ")
}

fn collect_pci_gpu_from_dir(
    dir: &std::path::Path,
    seen_slots: &mut Vec<String>,
    out: &mut Vec<(String, String)>,
) {
    let vendor = match fs::read_to_string(dir.join("vendor")) {
        Ok(s) => s.trim().trim_start_matches("0x").to_ascii_lowercase(),
        Err(_) => return,
    };
    let device = match fs::read_to_string(dir.join("device")) {
        Ok(s) => s.trim().trim_start_matches("0x").to_ascii_lowercase(),
        Err(_) => return,
    };
    if vendor.is_empty() || device.is_empty() {
        return;
    }
    // Skip virtual/emulated paravirtual VGA adapters (QEMU Bochs, VirtIO, Cirrus, VMware SVGA, QXL, Hyper-V)
    if matches!(
        vendor.as_str(),
        "1234" | "1af4" | "1013" | "15ad" | "1b36" | "1414" | "80ee"
    ) {
        return;
    }
    let slot = fs::canonicalize(dir)
        .ok()
        .map(|p| p.to_string_lossy().to_string())
        .unwrap_or_else(|| format!("{vendor}:{device}"));
    if seen_slots.iter().any(|s| s == &slot) {
        return;
    }
    seen_slots.push(slot);
    out.push((vendor, device));
}

fn load_pci_ids() -> Option<String> {
    for path in [
        "/usr/share/hwdata/pci.ids",
        "/usr/share/misc/pci.ids",
        "/usr/share/pci.ids",
        "/var/lib/pciutils/pci.ids",
    ] {
        if let Ok(content) = fs::read_to_string(path) {
            return Some(content);
        }
    }
    None
}

fn resolve_gpu_name(vendor: &str, device: &str, pci_ids: Option<&str>) -> String {
    let vendor_short = match vendor {
        "1002" => "AMD",
        "10de" => "NVIDIA",
        "8086" => "Intel",
        "1a03" => "ASPEED",
        "102b" => "Matrox",
        _ => "",
    };

    if let Some(ids) = pci_ids {
        if let Some(raw_dev) = lookup_pci_id(ids, vendor, device) {
            let clean = extract_gpu_marketing_name(&raw_dev);
            if !vendor_short.is_empty() && !clean.to_ascii_lowercase().starts_with(&vendor_short.to_ascii_lowercase()) {
                return format!("{vendor_short} {clean}");
            }
            return clean;
        }
    }

    if !vendor_short.is_empty() {
        format!("{vendor_short} GPU ({vendor}:{device})")
    } else {
        format!("GPU ({vendor}:{device})")
    }
}

pub(crate) fn lookup_pci_id(pci_ids: &str, vendor: &str, device: &str) -> Option<String> {
    let mut in_vendor = false;
    for line in pci_ids.lines() {
        if line.is_empty() || line.starts_with('#') {
            continue;
        }
        if !line.starts_with('\t') {
            if let Some(code) = line.split_whitespace().next() {
                in_vendor = code.eq_ignore_ascii_case(vendor);
            }
            continue;
        }
        if in_vendor && line.starts_with('\t') && !line.starts_with("\t\t") {
            let trimmed = line.trim_start_matches('\t');
            if let Some((code, rest)) = trimmed.split_once(char::is_whitespace) {
                if code.eq_ignore_ascii_case(device) {
                    return Some(rest.trim().to_string());
                }
            }
        }
    }
    None
}

fn extract_gpu_marketing_name(raw: &str) -> String {
    if let (Some(start), Some(end)) = (raw.find('['), raw.rfind(']')) {
        if end > start + 1 {
            return raw[start + 1..end].trim().to_string();
        }
    }
    raw.trim().to_string()
}

fn read_os_distro() -> String {
    let content = match fs::read_to_string("/etc/os-release") {
        Ok(c) => c,
        Err(_) => return "Linux".to_string(),
    };
    let mut name = None;
    for line in content.lines() {
        if let Some(rest) = line.strip_prefix("PRETTY_NAME=") {
            return rest.trim().trim_matches('"').to_string();
        }
        if let Some(rest) = line.strip_prefix("NAME=") {
            name = Some(rest.trim().trim_matches('"').to_string());
        }
    }
    name.unwrap_or_else(|| "Linux".to_string())
}

fn read_cpu_info() -> (String, usize) {
    let content = match fs::read_to_string("/proc/cpuinfo") {
        Ok(c) => c,
        Err(_) => {
            let cores = std::thread::available_parallelism()
                .map(|n| n.get())
                .unwrap_or(1);
            return ("Unknown CPU".to_string(), cores);
        }
    };
    let mut model = String::new();
    let mut cores = 0usize;

    for line in content.lines() {
        if let Some((k, v)) = line.split_once(':') {
            let key = k.trim();
            let val = v.trim();
            if key == "processor" {
                cores += 1;
            } else if model.is_empty() && matches!(key, "model name" | "Model" | "Hardware" | "cpu model") && !val.is_empty() {
                model = val.to_string();
            }
        }
    }
    if cores == 0 {
        cores = std::thread::available_parallelism()
            .map(|n| n.get())
            .unwrap_or(1);
    }
    if model.is_empty() {
        model = format!("{} CPU", std::env::consts::ARCH);
    }
    (model, cores)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn meminfo_uses_physical_memory_without_swap() {
        let sample = "\
MemTotal:       16384000 kB
MemFree:         2000000 kB
MemAvailable:   10384000 kB
Buffers:          500000 kB
Cached:          4000000 kB
SwapTotal:       8192000 kB
SwapFree:        4096000 kB
";
        let mem = parse_meminfo(sample);
        assert_eq!(mem.total_bytes, 16384000 * 1024);
        assert_eq!(mem.used_bytes, 6000000 * 1024);
    }

    #[test]
    fn virtualization_classifier_handles_vms_and_bare_metal() {
        assert_eq!(classify_vm_from_dmi("Standard PC (Q35 + ICH9, 2009) QEMU SeaBIOS", true), "KVM");
        assert_eq!(classify_vm_from_dmi("VMware Virtual Platform VMware, Inc.", true), "VMware");
        assert_eq!(classify_vm_from_dmi("Virtual Machine Microsoft Corporation", true), "Hyper-V");
        assert_eq!(classify_vm_from_dmi("Unknown Vendor", true), "VM");
        assert_eq!(classify_vm_from_dmi("System Product Name ASUS American Megatrends", false), "");
    }
}
