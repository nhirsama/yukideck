use serde::Serialize;
use std::fs;
use std::net::{IpAddr, SocketAddr, TcpStream, ToSocketAddrs};
use std::path::PathBuf;
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant};

#[derive(Debug, Clone, Serialize)]
pub struct ReportNetwork {
    pub boot_id: String,
    pub boot_rx_bytes: u64,
    pub boot_tx_bytes: u64,
    pub rx_bps: u64,
    pub tx_bps: u64,
}

#[derive(Debug, Clone, Serialize, Default, PartialEq, Eq)]
pub struct ReportEndpoints {
    #[serde(skip_serializing_if = "Option::is_none")]
    pub public_ipv4: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub public_ipv6: Option<String>,
}

pub struct NetworkSampler {
    boot_id: String,
    include: Vec<String>,
    exclude: Vec<String>,
    prev_rx: Option<u64>,
    prev_tx: Option<u64>,
    prev_at: Option<Instant>,
}

impl NetworkSampler {
    pub fn new(iface_rules: &[String]) -> Self {
        let mut include = Vec::new();
        let mut exclude = Vec::new();
        for r in iface_rules {
            let t = r.trim();
            if let Some(ex) = t.strip_prefix('-') {
                if !ex.is_empty() {
                    exclude.push(ex.to_string());
                }
            } else if !t.is_empty() {
                include.push(t.to_string());
            }
        }
        let boot_id = read_boot_id();
        let (rx, tx) = read_net_totals(&include, &exclude);
        Self {
            boot_id,
            include,
            exclude,
            prev_rx: Some(rx),
            prev_tx: Some(tx),
            prev_at: Some(Instant::now()),
        }
    }

    pub fn sample(&mut self) -> ReportNetwork {
        let now = Instant::now();
        let (rx, tx) = read_net_totals(&self.include, &self.exclude);
        let (rx_bps, tx_bps) = match (self.prev_rx, self.prev_tx, self.prev_at) {
            (Some(prx), Some(ptx), Some(pat)) => {
                let dt = now.duration_since(pat).as_secs_f64();
                if dt > 0.05 {
                    let drx = rx.saturating_sub(prx) as f64 / dt;
                    let dtx = tx.saturating_sub(ptx) as f64 / dt;
                    (drx.round() as u64, dtx.round() as u64)
                } else {
                    (0, 0)
                }
            }
            _ => (0, 0),
        };
        self.prev_rx = Some(rx);
        self.prev_tx = Some(tx);
        self.prev_at = Some(now);

        ReportNetwork {
            boot_id: self.boot_id.clone(),
            boot_rx_bytes: rx,
            boot_tx_bytes: tx,
            rx_bps,
            tx_bps,
        }
    }
}

fn read_boot_id() -> String {
    fs::read_to_string("/proc/sys/kernel/random/boot_id")
        .map(|s| s.trim().to_string())
        .unwrap_or_else(|_| "unknown-boot".to_string())
}

fn read_net_totals(include: &[String], exclude: &[String]) -> (u64, u64) {
    let Ok(entries) = fs::read_dir("/sys/class/net") else {
        return (0, 0);
    };
    let mut all_ifaces: Vec<String> = entries
        .filter_map(|e| e.ok())
        .filter_map(|e| e.file_name().into_string().ok())
        .collect();
    all_ifaces.sort();

    let selected: Vec<String> = if !include.is_empty() {
        all_ifaces
            .into_iter()
            .filter(|name| include.iter().any(|inc| inc == name) && !exclude.iter().any(|ex| ex == name))
            .collect()
    } else {
        // First try strictly non-virtual physical/hypervisor NICs (symlink does NOT resolve under /virtual/)
        let physical: Vec<String> = all_ifaces
            .iter()
            .filter(|name| {
                !exclude.iter().any(|ex| ex == *name) && is_physical_nic(name)
            })
            .cloned()
            .collect();
        if !physical.is_empty() {
            physical
        } else {
            // Container / OpenVZ fallback: pick primary non-loopback non-bridge/veth/tunnel interfaces
            all_ifaces
                .into_iter()
                .filter(|name| {
                    !exclude.iter().any(|ex| ex == name) && !is_excluded_virtual_nic_name(name)
                })
                .collect()
        }
    };

    let mut total_rx = 0u64;
    let mut total_tx = 0u64;
    for iface in selected {
        let base = PathBuf::from("/sys/class/net").join(&iface).join("statistics");
        let rx = fs::read_to_string(base.join("rx_bytes"))
            .ok()
            .and_then(|s| s.trim().parse::<u64>().ok())
            .unwrap_or(0);
        let tx = fs::read_to_string(base.join("tx_bytes"))
            .ok()
            .and_then(|s| s.trim().parse::<u64>().ok())
            .unwrap_or(0);
        total_rx = total_rx.saturating_add(rx);
        total_tx = total_tx.saturating_add(tx);
    }
    (total_rx, total_tx)
}

fn is_physical_nic(name: &str) -> bool {
    if name == "lo" || is_excluded_virtual_nic_name(name) {
        return false;
    }
    let path = PathBuf::from("/sys/class/net").join(name);
    match fs::read_link(&path) {
        Ok(target) => !target.to_string_lossy().contains("/virtual/"),
        Err(_) => false,
    }
}

pub(crate) fn is_excluded_virtual_nic_name(name: &str) -> bool {
    name == "lo"
        || name.starts_with("docker")
        || name.starts_with("veth")
        || name.starts_with("br-")
        || name.starts_with("virbr")
        || name.starts_with("cni")
        || name.starts_with("flannel")
        || name.starts_with("cali")
        || name.starts_with("kube")
        || name.starts_with("tun")
        || name.starts_with("tap")
        || name.starts_with("wg")
        || name.starts_with("tailscale")
        || name.starts_with("zt")
        || name.starts_with("dummy")
        || name.starts_with("bond")
        || name.starts_with("sit")
        || name.starts_with("ip6tnl")
        || name.starts_with("gre")
        || name.contains('.')
}

// --- Background Low-Frequency Dual-Stack Public IP Prober (startup + every 6h) ---

#[derive(Default)]
struct EndpointState {
    endpoints: ReportEndpoints,
    version: u64,
}

pub struct EndpointProber {
    state: Arc<Mutex<EndpointState>>,
}

impl EndpointProber {
    pub fn start(disabled: bool) -> Self {
        let state = Arc::new(Mutex::new(EndpointState::default()));
        if !disabled {
            let shared = Arc::clone(&state);
            thread::spawn(move || loop {
                let v4 = probe_public_ip(false);
                let v6 = probe_public_ip(true).or_else(read_local_global_ipv6);
                let has_any = v4.is_some() || v6.is_some();
                let new_ep = ReportEndpoints {
                    public_ipv4: v4,
                    public_ipv6: v6,
                };
                if let Ok(mut guard) = shared.lock() {
                    if guard.endpoints != new_ep || guard.version == 0 {
                        guard.endpoints = new_ep;
                        guard.version += 1;
                    }
                }
                let wait_secs = if has_any { 6 * 3600 } else { 60 };
                thread::sleep(Duration::from_secs(wait_secs));
            });
        }
        Self { state }
    }

    pub fn snapshot(&self) -> (ReportEndpoints, u64) {
        if let Ok(guard) = self.state.lock() {
            (guard.endpoints.clone(), guard.version)
        } else {
            (ReportEndpoints::default(), 0)
        }
    }
}

/// Probes public IPv4 or IPv6 synchronously once (used for --dry-run / --once).
pub fn probe_endpoints_once(disabled: bool) -> ReportEndpoints {
    if disabled {
        return ReportEndpoints::default();
    }
    ReportEndpoints {
        public_ipv4: probe_public_ip(false),
        public_ipv6: probe_public_ip(true).or_else(read_local_global_ipv6),
    }
}

fn probe_public_ip(want_v6: bool) -> Option<String> {
    let urls: &[&str] = if want_v6 {
        &[
            "https://api-ipv6.ip.sb/ip",
            "https://v6.ident.me",
            "https://ipv6.icanhazip.com",
            "https://[2606:4700:4700::1111]/cdn-cgi/trace",
        ]
    } else {
        &[
            "https://api-ipv4.ip.sb/ip",
            "https://ip.3322.net",
            "https://v4.ident.me",
            "https://ipv4.icanhazip.com",
            "https://1.1.1.1/cdn-cgi/trace",
        ]
    };

    let agent = ureq::AgentBuilder::new()
        .timeout_connect(Duration::from_secs(3))
        .timeout_read(Duration::from_secs(3))
        .timeout(Duration::from_secs(4))
        .resolver(move |addr: &str| {
            let resolved: Vec<SocketAddr> = addr
                .to_socket_addrs()?
                .filter(|sa| sa.is_ipv6() == want_v6)
                .collect();
            Ok(resolved)
        })
        .build();

    for url in urls {
        let Ok(resp) = agent.get(url).set("User-Agent", "yukideck-probe").call() else {
            continue;
        };
        if resp.status() != 200 {
            continue;
        }
        let Ok(body) = resp.into_string() else {
            continue;
        };
        if let Some(ip) = extract_ip_from_body(&body, want_v6) {
            return Some(ip);
        }
    }
    let _ = TcpStream::connect_timeout; // keep std::net import explicit if needed
    None
}

/// Reads the first global unicast IPv6 address (2000::/3) directly from Linux `/proc/net/if_inet6`.
/// Useful as a zero-network fallback on dual-stack routers/servers when external IPv6 echo probes fail.
fn read_local_global_ipv6() -> Option<String> {
    let content = fs::read_to_string("/proc/net/if_inet6").ok()?;
    parse_global_ipv6_from_proc(&content)
}

pub(crate) fn parse_global_ipv6_from_proc(content: &str) -> Option<String> {
    for line in content.lines() {
        let cols: Vec<&str> = line.split_whitespace().collect();
        if cols.len() < 6 {
            continue;
        }
        let hex = cols[0];
        let scope = cols[3];
        let iface = cols[5];
        // scope "00" = global scope; skip loopback and virtual tunnel/container interfaces
        if hex.len() != 32 || scope != "00" || is_excluded_virtual_nic_name(iface) {
            continue;
        }
        let mut bytes = [0u8; 16];
        let mut ok = true;
        for i in 0..16 {
            match u8::from_str_radix(&hex[i * 2..i * 2 + 2], 16) {
                Ok(b) => bytes[i] = b,
                Err(_) => {
                    ok = false;
                    break;
                }
            }
        }
        if !ok {
            continue;
        }
        // Global Unicast IPv6 is 2000::/3 (top 3 bits == 001 -> first byte in 0x20..=0x3f)
        if (bytes[0] & 0xe0) != 0x20 {
            continue;
        }
        let addr = std::net::Ipv6Addr::from(bytes);
        return Some(addr.to_string());
    }
    None
}

pub(crate) fn extract_ip_from_body(body: &str, want_v6: bool) -> Option<String> {
    // Support Cloudflare cdn-cgi/trace (`ip=...`) and plain single-line IP endpoints.
    for line in body.lines() {
        let candidate = line.trim().strip_prefix("ip=").unwrap_or(line.trim());
        if let Ok(ip) = candidate.parse::<IpAddr>() {
            if ip.is_ipv6() == want_v6 && !ip.is_loopback() && !ip.is_unspecified() {
                return Some(ip.to_string());
            }
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_trace_and_plain_ip_responses() {
        assert_eq!(
            extract_ip_from_body("fl=123\nip=203.0.113.42\nloc=HK\n", false),
            Some("203.0.113.42".to_string())
        );
        assert_eq!(
            extract_ip_from_body("2400:8902::1\n", true),
            Some("2400:8902::1".to_string())
        );
        assert_eq!(extract_ip_from_body("203.0.113.42\n", true), None);
    }

    #[test]
    fn filters_virtual_nic_names() {
        assert!(is_excluded_virtual_nic_name("lo"));
        assert!(is_excluded_virtual_nic_name("docker0"));
        assert!(is_excluded_virtual_nic_name("veth1a2b3c"));
        assert!(is_excluded_virtual_nic_name("wg0"));
        assert!(is_excluded_virtual_nic_name("eth0.100"));
        assert!(!is_excluded_virtual_nic_name("eth0"));
        assert!(!is_excluded_virtual_nic_name("enp3s0"));
    }
}
