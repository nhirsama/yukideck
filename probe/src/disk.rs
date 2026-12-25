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
    pub physical_disks: Vec<PhysicalDisk>,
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

    // Parse /proc/self/mountinfo and deduplicate filesystems by (canonical source device, superblock major:minor).
    let mut total_bytes: u64 = 0;
    let mut used_bytes: u64 = 0;
    let mut seen_fs: HashSet<String> = HashSet::new();

    if let Ok(mountinfo) = fs::read_to_string("/proc/self/mountinfo") {
        for line in mountinfo.lines() {
            let Some(entry) = parse_mountinfo_line(line) else {
                continue;
            };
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
                total_bytes = total_bytes.saturating_add(fs_total);
                used_bytes = used_bytes.saturating_add(fs_used);
                if let Some(idx) = disk_idx {
                    disks[idx].fs_total_bytes = disks[idx].fs_total_bytes.saturating_add(fs_total);
                    disks[idx].fs_used_bytes = disks[idx].fs_used_bytes.saturating_add(fs_used);
                }
            }
        }
    }

    ReportDisk {
        total_bytes,
        used_bytes,
        physical_disks: disks,
    }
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
}
