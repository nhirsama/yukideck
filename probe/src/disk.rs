use serde::Serialize;
use std::collections::{HashMap, HashSet};
use std::ffi::CString;
use std::fs;
use std::path::{Path, PathBuf};

#[derive(Debug, Clone, Serialize)]
pub struct PhysicalDisk {
    pub device: String,
    pub model: String,
    pub kind: String,
    pub physical_bytes: u64,
    pub fs_total_bytes: u64,
    pub fs_used_bytes: u64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub temp_c: Option<f64>,
}

#[derive(Debug, Clone, Serialize)]
pub struct ReportDisk {
    pub total_bytes: u64,
    pub used_bytes: u64,
    pub read_bps: u64,
    pub write_bps: u64,
    pub read_bytes_delta: u64,
    pub write_bytes_delta: u64,
    pub physical_disks: Vec<PhysicalDisk>,
}

#[derive(Debug, Clone, Copy, Default)]
pub struct DiskIoSample {
    pub read_bps: u64,
    pub write_bps: u64,
    pub read_bytes_delta: u64,
    pub write_bytes_delta: u64,
}

/// Samples physical block device read/write throughput from `/proc/diskstats`.
/// Linux always reports sector counts in 512-byte units regardless of physical block size.
pub struct DiskIoSampler {
    prev: HashMap<String, (u64, u64)>,
    prev_at: Option<std::time::Instant>,
}

impl DiskIoSampler {
    pub fn new(disks: &[PhysicalDisk]) -> Self {
        let allowed = physical_block_names(disks);
        let snap = read_diskstats_snapshot(&allowed);
        Self {
            prev: snap,
            prev_at: Some(std::time::Instant::now()),
        }
    }

    pub fn sample(&mut self, disks: &[PhysicalDisk]) -> DiskIoSample {
        let now = std::time::Instant::now();
        let allowed = physical_block_names(disks);
        let cur = read_diskstats_snapshot(&allowed);

        let mut delta_read_bytes: u64 = 0;
        let mut delta_write_bytes: u64 = 0;

        for (dev, &(r_sec, w_sec)) in &cur {
            if let Some(&(pr_sec, pw_sec)) = self.prev.get(dev) {
                delta_read_bytes = delta_read_bytes
                    .saturating_add(r_sec.saturating_sub(pr_sec).saturating_mul(512));
                delta_write_bytes = delta_write_bytes
                    .saturating_add(w_sec.saturating_sub(pw_sec).saturating_mul(512));
            }
        }

        let (read_bps, write_bps) = match self.prev_at {
            Some(pat) => {
                let dt = now.duration_since(pat).as_secs_f64();
                if dt > 0.05 {
                    (
                        (delta_read_bytes as f64 / dt).round() as u64,
                        (delta_write_bytes as f64 / dt).round() as u64,
                    )
                } else {
                    (0, 0)
                }
            }
            None => (0, 0),
        };

        self.prev = cur;
        self.prev_at = Some(now);

        DiskIoSample {
            read_bps,
            write_bps,
            read_bytes_delta: delta_read_bytes,
            write_bytes_delta: delta_write_bytes,
        }
    }
}

fn physical_block_names(disks: &[PhysicalDisk]) -> HashSet<&str> {
    disks
        .iter()
        .filter(|d| d.kind != "flash" && !d.device.is_empty())
        .map(|d| d.device.as_str())
        .collect()
}

fn read_diskstats_snapshot(allowed: &HashSet<&str>) -> HashMap<String, (u64, u64)> {
    if allowed.is_empty() {
        return HashMap::new();
    }
    let Ok(content) = fs::read_to_string("/proc/diskstats") else {
        return HashMap::new();
    };
    parse_diskstats(&content, allowed)
}

pub(crate) fn parse_diskstats(
    content: &str,
    allowed: &HashSet<&str>,
) -> HashMap<String, (u64, u64)> {
    let mut out = HashMap::new();
    for line in content.lines() {
        let mut parts = line.split_whitespace();
        let _major = match parts.next() {
            Some(v) => v,
            None => continue,
        };
        let _minor = match parts.next() {
            Some(v) => v,
            None => continue,
        };
        let dev = match parts.next() {
            Some(v) => v,
            None => continue,
        };
        if !allowed.contains(dev) {
            continue;
        }
        // Fields after device name (0-indexed):
        // 0: reads_completed, 1: reads_merged, 2: sectors_read, 3: ms_reading,
        // 4: writes_completed, 5: writes_merged, 6: sectors_written
        let _r_comp = parts.next();
        let _r_merged = parts.next();
        let Some(r_sec) = parts.next().and_then(|s| s.parse::<u64>().ok()) else {
            continue;
        };
        let _r_ms = parts.next();
        let _w_comp = parts.next();
        let _w_merged = parts.next();
        let Some(w_sec) = parts.next().and_then(|s| s.parse::<u64>().ok()) else {
            continue;
        };
        out.insert(dev.to_string(), (r_sec, w_sec));
    }
    out
}

/// Enumerates real physical block devices from `/sys/block`, maps dm/LVM/LUKS slaves and partitions
/// back to their parent physical disk, deduplicates mounted filesystems from `/proc/self/mountinfo`
/// (preventing Btrfs subvolume and Docker bind-mount double-counting), and queries `statvfs`.
pub fn collect_disks() -> ReportDisk {
    let mut disks: Vec<PhysicalDisk> = Vec::new();
    let mut dev_to_disk_idx: HashMap<String, usize> = HashMap::new();
    let mut majmin_to_disk_idx: HashMap<String, usize> = HashMap::new();

    if let Ok(entries) = fs::read_dir("/sys/block") {
        let mut names: Vec<String> = entries
            .filter_map(|e| e.ok())
            .filter_map(|e| e.file_name().into_string().ok())
            .collect();
        names.sort();

        for dev in names {
            if is_ignored_block_name(&dev) {
                continue;
            }
            let block_path = PathBuf::from("/sys/block").join(&dev);
            if is_virtual_block(&block_path) {
                continue;
            }
            let sectors = read_u64(&block_path.join("size")).unwrap_or(0);
            if sectors == 0 {
                continue;
            }
            let physical_bytes = sectors.saturating_mul(512);
            let kind = detect_disk_kind(&dev, &block_path);
            let model = read_disk_model(&dev, &block_path, &kind);
            let temp_c = read_disk_temp(&block_path);

            let idx = disks.len();
            disks.push(PhysicalDisk {
                device: dev.clone(),
                model,
                kind,
                physical_bytes,
                fs_total_bytes: 0,
                fs_used_bytes: 0,
                temp_c,
            });

            // Register the whole disk device + its major:minor
            dev_to_disk_idx.insert(dev.clone(), idx);
            if let Some(mm) = read_trimmed(&block_path.join("dev")) {
                majmin_to_disk_idx.insert(mm, idx);
            }

            // Register direct partitions under /sys/block/<dev>/<part>/dev
            if let Ok(sub) = fs::read_dir(&block_path) {
                for entry in sub.filter_map(|e| e.ok()) {
                    let pname = match entry.file_name().into_string() {
                        Ok(s) => s,
                        Err(_) => continue,
                    };
                    if !pname.starts_with(&dev) {
                        continue;
                    }
                    let pdev_file = entry.path().join("dev");
                    if let Some(mm) = read_trimmed(&pdev_file) {
                        dev_to_disk_idx.insert(pname, idx);
                        majmin_to_disk_idx.insert(mm, idx);
                    }
                }
            }
        }
    }

    // Resolve device-mapper / mdraid virtual block devices (dm-*, md*) back to underlying physical disks.
    resolve_slaves_mapping(&mut dev_to_disk_idx, &mut majmin_to_disk_idx);

    // Aggregate onboard hardware NAND/NOR flash chips from /sys/class/mtd (embedded/router boards).
    let first_flash_idx = append_mtd_flash_disks(&mut disks);

    // Parse /proc/self/mountinfo and deduplicate filesystems by (canonical source device, superblock major:minor).
    let mut total_bytes: u64 = 0;
    let mut used_bytes: u64 = 0;
    let mut seen_fs: HashSet<String> = HashSet::new();
    let mut has_dev_mount = false;

    if let Ok(mountinfo) = fs::read_to_string("/proc/self/mountinfo") {
        let mut parsed_entries: Vec<MountInfoEntry> = Vec::new();
        for line in mountinfo.lines() {
            if let Some(entry) = parse_mountinfo_line(line) {
                parsed_entries.push(entry);
            }
        }

        // Pass 1: standard block-device mounts (/dev/*)
        for entry in &parsed_entries {
            if is_ignored_fstype(&entry.fstype) {
                continue;
            }
            if !entry.source.starts_with("/dev/") {
                continue;
            }

            let canonical_dev = fs::canonicalize(&entry.source)
                .ok()
                .and_then(|p| p.file_name().map(|n| n.to_string_lossy().to_string()))
                .or_else(|| {
                    Path::new(&entry.source)
                        .file_name()
                        .map(|n| n.to_string_lossy().to_string())
                });
            let Some(dev_name) = canonical_dev else {
                continue;
            };

            let disk_idx = dev_to_disk_idx
                .get(&dev_name)
                .copied()
                .or_else(|| majmin_to_disk_idx.get(&entry.maj_min).copied());

            // Only count mounts backed by real physical disks (or if in container/VPS where /sys/block is hidden,
            // fallback to non-virtual /dev/* devices).
            if disk_idx.is_none() && !disks.is_empty() {
                continue;
            }

            // Deduplicate Btrfs subvolumes & bind mounts sharing the exact same backing block device + superblock.
            let dedup_key = format!("{}|{}", dev_name, entry.maj_min);
            if !seen_fs.insert(dedup_key) {
                continue;
            }

            if let Some((fs_total, fs_used)) = statvfs_usage(&entry.mount_point) {
                if fs_total == 0 {
                    continue;
                }
                has_dev_mount = true;
                total_bytes = total_bytes.saturating_add(fs_total);
                used_bytes = used_bytes.saturating_add(fs_used);
                if let Some(idx) = disk_idx {
                    disks[idx].fs_total_bytes = disks[idx].fs_total_bytes.saturating_add(fs_total);
                    disks[idx].fs_used_bytes = disks[idx].fs_used_bytes.saturating_add(fs_used);
                }
            }
        }

        // Pass 2: writable MTD/UBI flash filesystems (ubifs/jffs2/yaffs, or root/overlay on flash-only boards).
        for entry in &parsed_entries {
            let is_direct_flash_fs = is_writable_flash_fstype(&entry.fstype);
            let is_flash_overlay = first_flash_idx.is_some()
                && !has_dev_mount
                && entry.fstype == "overlay"
                && (entry.mount_point == "/" || entry.mount_point == "/overlay");
            if !is_direct_flash_fs && !is_flash_overlay {
                continue;
            }

            let dedup_key = format!("flash|{}|{}", entry.fstype, entry.maj_min);
            if !seen_fs.insert(dedup_key) {
                continue;
            }

            if let Some((fs_total, fs_used)) = statvfs_usage(&entry.mount_point) {
                if fs_total == 0 {
                    continue;
                }
                total_bytes = total_bytes.saturating_add(fs_total);
                used_bytes = used_bytes.saturating_add(fs_used);
                if let Some(idx) = first_flash_idx {
                    disks[idx].fs_total_bytes = disks[idx].fs_total_bytes.saturating_add(fs_total);
                    disks[idx].fs_used_bytes = disks[idx].fs_used_bytes.saturating_add(fs_used);
                }
            }
        }
    }

    ReportDisk {
        total_bytes,
        used_bytes,
        read_bps: 0,
        write_bps: 0,
        read_bytes_delta: 0,
        write_bytes_delta: 0,
        physical_disks: disks,
    }
}

fn append_mtd_flash_disks(disks: &mut Vec<PhysicalDisk>) -> Option<usize> {
    let entries = fs::read_dir("/sys/class/mtd").ok()?;
    let mut raw_parts: Vec<(String, String, u64)> = Vec::new();

    for entry in entries.filter_map(|e| e.ok()) {
        let name = match entry.file_name().into_string() {
            Ok(s) => s,
            Err(_) => continue,
        };
        // Only match primary mtdN entries (skip mtdNro read-only aliases).
        let Some(suffix) = name.strip_prefix("mtd") else {
            continue;
        };
        if suffix.is_empty() || !suffix.bytes().all(|b| b.is_ascii_digit()) {
            continue;
        }
        let dir = entry.path();
        let mtd_type = read_trimmed(&dir.join("type"))
            .unwrap_or_default()
            .to_ascii_lowercase();
        let Some(flash_family) = classify_mtd_hardware_type(&mtd_type) else {
            continue;
        };
        let size = read_u64(&dir.join("size")).unwrap_or(0);
        if size == 0 {
            continue;
        }
        let parent_key = fs::canonicalize(dir.join("device"))
            .ok()
            .map(|p| p.to_string_lossy().to_string())
            .unwrap_or_else(|| flash_family.to_string());
        raw_parts.push((parent_key, flash_family.to_string(), size));
    }

    if raw_parts.is_empty() {
        return None;
    }

    let grouped = aggregate_mtd_chips(&raw_parts);
    let first_idx = disks.len();
    for disk in grouped {
        disks.push(disk);
    }
    Some(first_idx)
}

pub(crate) fn classify_mtd_hardware_type(mtd_type: &str) -> Option<&'static str> {
    match mtd_type {
        "nand" | "mlc-nand" => Some("nand"),
        "nor" | "dataflash" => Some("nor"),
        _ => None, // Skip logical UBI volumes ("ubi"), RAM/ROM stubs, etc.
    }
}

pub(crate) fn aggregate_mtd_chips(parts: &[(String, String, u64)]) -> Vec<PhysicalDisk> {
    let mut by_parent: HashMap<String, (String, u64)> = HashMap::new();
    for (parent, family, size) in parts {
        let entry = by_parent
            .entry(parent.clone())
            .or_insert_with(|| (family.clone(), 0));
        entry.1 = entry.1.saturating_add(*size);
    }

    let mut keys: Vec<String> = by_parent.keys().cloned().collect();
    keys.sort();

    let mut family_counts: HashMap<String, usize> = HashMap::new();
    let mut out = Vec::with_capacity(keys.len());
    for key in keys {
        let (family, total_bytes) = &by_parent[&key];
        let idx = family_counts.entry(family.clone()).or_insert(0);
        let dev_name = format!("{family}{idx}");
        *idx += 1;
        let model = match family.as_str() {
            "nand" => "NAND Flash",
            "nor" => "NOR Flash",
            _ => "Flash",
        };
        out.push(PhysicalDisk {
            device: dev_name,
            model: model.to_string(),
            kind: "flash".to_string(),
            physical_bytes: *total_bytes,
            fs_total_bytes: 0,
            fs_used_bytes: 0,
            temp_c: None,
        });
    }
    out
}

fn is_writable_flash_fstype(fs: &str) -> bool {
    matches!(fs, "ubifs" | "jffs2" | "yaffs" | "yaffs2")
}

fn resolve_slaves_mapping(
    dev_to_disk_idx: &mut HashMap<String, usize>,
    majmin_to_disk_idx: &mut HashMap<String, usize>,
) {
    // Up to 4 passes handles stacked LVM-on-LUKS-on-MDRAID cleanly without recursion risk.
    for _ in 0..4 {
        let mut changed = false;
        let Ok(entries) = fs::read_dir("/sys/block") else {
            break;
        };
        for entry in entries.filter_map(|e| e.ok()) {
            let Ok(dev) = entry.file_name().into_string() else {
                continue;
            };
            if dev_to_disk_idx.contains_key(&dev) {
                continue;
            }
            let slaves_dir = entry.path().join("slaves");
            let Ok(slaves) = fs::read_dir(slaves_dir) else {
                continue;
            };
            for s in slaves.filter_map(|e| e.ok()) {
                let Ok(sname) = s.file_name().into_string() else {
                    continue;
                };
                if let Some(&idx) = dev_to_disk_idx.get(&sname) {
                    dev_to_disk_idx.insert(dev.clone(), idx);
                    if let Some(mm) = read_trimmed(&entry.path().join("dev")) {
                        majmin_to_disk_idx.insert(mm, idx);
                    }
                    changed = true;
                    break;
                }
            }
        }
        if !changed {
            break;
        }
    }
}

fn is_ignored_block_name(name: &str) -> bool {
    name.starts_with("loop")
        || name.starts_with("ram")
        || name.starts_with("zram")
        || name.starts_with("dm-")
        || name.starts_with("md")
        || name.starts_with("mtdblock")
        || name.starts_with("sr")
        || name.starts_with("fd")
        || name.starts_with("nbd")
}

fn is_virtual_block(block_path: &Path) -> bool {
    match fs::read_link(block_path) {
        Ok(target) => target.to_string_lossy().contains("/virtual/"),
        Err(_) => false,
    }
}

fn detect_disk_kind(dev: &str, block_path: &Path) -> String {
    if dev.starts_with("nvme") {
        return "nvme".to_string();
    }
    if dev.starts_with("vd") || dev.starts_with("xvd") {
        return "virtio".to_string();
    }
    match read_u64(&block_path.join("queue/rotational")) {
        Some(0) => "ssd".to_string(),
        Some(1) => "hdd".to_string(),
        _ => "other".to_string(),
    }
}

fn read_disk_model(dev: &str, block_path: &Path, kind: &str) -> String {
    if let Some(m) = read_trimmed(&block_path.join("device/model")) {
        if !m.is_empty() {
            return m;
        }
    }
    if let Some(m) = read_trimmed(&block_path.join("device/name")) {
        if !m.is_empty() {
            return m;
        }
    }
    if kind == "virtio" {
        return "VirtIO Disk".to_string();
    }
    dev.to_string()
}

fn read_disk_temp(block_path: &Path) -> Option<f64> {
    // Check /sys/block/<dev>/device/hwmon*/temp1_input and /sys/block/<dev>/device/hwmon/hwmon*/temp1_input
    let dev_dir = block_path.join("device");
    if let Ok(entries) = fs::read_dir(&dev_dir) {
        for e in entries.filter_map(|e| e.ok()) {
            let name = e.file_name().to_string_lossy().to_string();
            if !name.starts_with("hwmon") {
                continue;
            }
            if let Some(t) = read_temp_in_dir(&e.path()) {
                return Some(t);
            }
            if let Ok(sub) = fs::read_dir(e.path()) {
                for se in sub.filter_map(|e| e.ok()) {
                    if let Some(t) = read_temp_in_dir(&se.path()) {
                        return Some(t);
                    }
                }
            }
        }
    }
    None
}

fn read_temp_in_dir(dir: &Path) -> Option<f64> {
    let raw = read_trimmed(&dir.join("temp1_input"))?;
    let milli: f64 = raw.parse().ok()?;
    let c = milli / 1000.0;
    if c > -50.0 && c < 150.0 {
        Some((c * 10.0).round() / 10.0)
    } else {
        None
    }
}

struct MountInfoEntry {
    maj_min: String,
    mount_point: String,
    fstype: String,
    source: String,
}

fn parse_mountinfo_line(line: &str) -> Option<MountInfoEntry> {
    let (left, right) = line.split_once(" - ")?;
    let lparts: Vec<&str> = left.split(' ').collect();
    if lparts.len() < 5 {
        return None;
    }
    let maj_min = lparts[2].to_string();
    let mount_point = unescape_mount_path(lparts[4]);

    let rparts: Vec<&str> = right.split(' ').collect();
    if rparts.len() < 2 {
        return None;
    }
    let fstype = rparts[0].to_string();
    let source = unescape_mount_path(rparts[1]);

    Some(MountInfoEntry {
        maj_min,
        mount_point,
        fstype,
        source,
    })
}

fn unescape_mount_path(s: &str) -> String {
    s.replace("\\040", " ")
        .replace("\\011", "\t")
        .replace("\\012", "\n")
        .replace("\\134", "\\")
}

fn is_ignored_fstype(fs: &str) -> bool {
    matches!(
        fs,
        "tmpfs"
            | "devtmpfs"
            | "proc"
            | "sysfs"
            | "devpts"
            | "cgroup"
            | "cgroup2"
            | "pstore"
            | "efivarfs"
            | "bpf"
            | "tracefs"
            | "debugfs"
            | "securityfs"
            | "hugetlbfs"
            | "mqueue"
            | "configfs"
            | "fusectl"
            | "autofs"
            | "overlay"
            | "squashfs"
            | "ramfs"
            | "nsfs"
            | "nfs"
            | "nfs4"
            | "cifs"
            | "smb3"
            | "sshfs"
            | "iso9660"
    ) || fs.starts_with("fuse.")
}

fn statvfs_usage(path: &str) -> Option<(u64, u64)> {
    let cpath = CString::new(path).ok()?;
    let mut stat: libc::statvfs = unsafe { std::mem::zeroed() };
    let rc = unsafe { libc::statvfs(cpath.as_ptr(), &mut stat) };
    if rc != 0 {
        return None;
    }
    let bsize = if stat.f_frsize > 0 {
        stat.f_frsize as u64
    } else {
        stat.f_bsize as u64
    };
    let total = (stat.f_blocks as u64).saturating_mul(bsize);
    let free = (stat.f_bfree as u64).saturating_mul(bsize);
    let used = total.saturating_sub(free);
    Some((total, used))
}

fn read_trimmed(path: &Path) -> Option<String> {
    fs::read_to_string(path).ok().map(|s| s.trim().to_string())
}

fn read_u64(path: &Path) -> Option<u64> {
    read_trimmed(path)?.parse::<u64>().ok()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_btrfs_mountinfo_entry() {
        let line = "986 817 0:31 /@home /home rw,relatime - btrfs /dev/nvme1n1p2 rw,compress=zstd:3";
        let m = parse_mountinfo_line(line).expect("should parse");
        assert_eq!(m.maj_min, "0:31");
        assert_eq!(m.mount_point, "/home");
        assert_eq!(m.fstype, "btrfs");
        assert_eq!(m.source, "/dev/nvme1n1p2");
    }

    #[test]
    fn aggregates_mtd_partitions_into_single_flash_chip() {
        assert_eq!(classify_mtd_hardware_type("nand"), Some("nand"));
        assert_eq!(classify_mtd_hardware_type("nor"), Some("nor"));
        assert_eq!(classify_mtd_hardware_type("ubi"), None);

        let parts = vec![
            ("/sys/devices/platform/soc/79b0000.qpic-nand".to_string(), "nand".to_string(), 37_748_736),
            ("/sys/devices/platform/soc/79b0000.qpic-nand".to_string(), "nand".to_string(), 32_505_856),
        ];
        let chips = aggregate_mtd_chips(&parts);
        assert_eq!(chips.len(), 1);
        assert_eq!(chips[0].device, "nand0");
        assert_eq!(chips[0].model, "NAND Flash");
        assert_eq!(chips[0].kind, "flash");
        assert_eq!(chips[0].physical_bytes, 70_254_592);
    }

    #[test]
    fn parses_proc_diskstats_for_physical_devices_only() {
        let sample = "\
 259       0 nvme0n1 1000 10 20480 500 2000 20 40960 800 0 100 1300 0 0 0 0
 259       1 nvme0n1p1 900 10 18000 450 1900 20 38000 700 0 90 1150 0 0 0 0
   8       0 sda 50 0 1024 10 100 0 2048 20 0 5 30
   7       0 loop0 10 0 200 1 0 0 0 0 0 0 1
";
        let allowed: HashSet<&str> = ["nvme0n1", "sda"].into_iter().collect();
        let parsed = parse_diskstats(sample, &allowed);
        assert_eq!(parsed.len(), 2);
        assert_eq!(parsed.get("nvme0n1"), Some(&(20480, 40960)));
        assert_eq!(parsed.get("sda"), Some(&(1024, 2048)));
        assert!(!parsed.contains_key("nvme0n1p1"));
        assert!(!parsed.contains_key("loop0"));
    }
}
