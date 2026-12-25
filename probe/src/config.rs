use serde::Deserialize;
use std::env;
use std::fs;
use std::path::PathBuf;

pub const PROBE_VERSION: &str = match option_env!("YUKIDECK_PROBE_VERSION") {
    Some(v) if !v.is_empty() => v,
    _ => env!("CARGO_PKG_VERSION"),
};

#[derive(Debug, Clone)]
pub struct ProbeConfig {
    pub server_url: String,
    pub api_key: String,
    pub node_id: String,
    pub interval_secs: u64,
    pub ifaces: Vec<String>,
    pub disable_ip_probe: bool,
    pub once: bool,
    pub dry_run: bool,
}

#[derive(Debug, Default, Deserialize)]
struct FileConfig {
    server_url: Option<String>,
    api_key: Option<String>,
    node_id: Option<String>,
    interval_secs: Option<u64>,
    ifaces: Option<Vec<String>>,
    disable_ip_probe: Option<bool>,
}

impl ProbeConfig {
    pub fn parse() -> Result<Self, String> {
        let args: Vec<String> = env::args().skip(1).collect();
        if args.iter().any(|a| a == "-h" || a == "--help") {
            print_usage();
            std::process::exit(0);
        }
        if args.iter().any(|a| a == "-V" || a == "--version") {
            println!("yukideck-probe {PROBE_VERSION}");
            std::process::exit(0);
        }

        let mut config_path: Option<PathBuf> = env::var("YUKIDECK_PROBE_CONFIG")
            .ok()
            .filter(|s| !s.trim().is_empty())
            .map(PathBuf::from);
        let mut cli_server: Option<String> = None;
        let mut cli_key: Option<String> = None;
        let mut cli_node: Option<String> = None;
        let mut cli_interval: Option<u64> = None;
        let mut cli_ifaces: Vec<String> = Vec::new();
        let mut cli_disable_ip = false;
        let mut once = false;
        let mut dry_run = false;

        let mut i = 0;
        while i < args.len() {
            match args[i].as_str() {
                "-c" | "--config" => {
                    i += 1;
                    let v = args.get(i).ok_or("--config requires a path")?;
                    config_path = Some(PathBuf::from(v));
                }
                "-s" | "--server" => {
                    i += 1;
                    cli_server = Some(args.get(i).ok_or("--server requires a URL")?.clone());
                }
                "-k" | "--key" => {
                    i += 1;
                    cli_key = Some(args.get(i).ok_or("--key requires an API key")?.clone());
                }
                "-n" | "--node" => {
                    i += 1;
                    cli_node = Some(args.get(i).ok_or("--node requires a node_id")?.clone());
                }
                "-i" | "--interval" => {
                    i += 1;
                    let raw = args.get(i).ok_or("--interval requires seconds")?;
                    let sec: u64 = raw
                        .parse()
                        .map_err(|_| format!("invalid --interval '{raw}'"))?;
                    cli_interval = Some(sec);
                }
                "--iface" => {
                    i += 1;
                    let raw = args.get(i).ok_or("--iface requires interface filter")?;
                    for part in raw.split(',') {
                        let t = part.trim();
                        if !t.is_empty() {
                            cli_ifaces.push(t.to_string());
                        }
                    }
                }
                "--disable-ip-probe" => {
                    cli_disable_ip = true;
                }
                "--once" => {
                    once = true;
                }
                "--dry-run" => {
                    dry_run = true;
                }
                other => {
                    return Err(format!("unknown argument: {other} (run with --help)"));
                }
            }
            i += 1;
        }

        let file_cfg = if let Some(path) = config_path {
            let text = fs::read_to_string(&path)
                .map_err(|e| format!("failed reading config {}: {e}", path.display()))?;
            toml::from_str::<FileConfig>(&text)
                .map_err(|e| format!("failed parsing config {}: {e}", path.display()))?
        } else {
            FileConfig::default()
        };

        let env_server = env::var("YUKIDECK_PROBE_SERVER").ok().filter(|s| !s.trim().is_empty());
        let env_key = env::var("YUKIDECK_PROBE_KEY").ok().filter(|s| !s.trim().is_empty());
        let env_node = env::var("YUKIDECK_PROBE_NODE").ok().filter(|s| !s.trim().is_empty());
        let env_interval = env::var("YUKIDECK_PROBE_INTERVAL")
            .ok()
            .and_then(|s| s.trim().parse::<u64>().ok());
        let env_ifaces: Vec<String> = env::var("YUKIDECK_PROBE_IFACE")
            .ok()
            .map(|s| {
                s.split(',')
                    .map(|p| p.trim().to_string())
                    .filter(|p| !p.is_empty())
                    .collect()
            })
            .unwrap_or_default();
        let env_disable_ip = env::var("YUKIDECK_PROBE_DISABLE_IP_PROBE")
            .ok()
            .map(|v| matches!(v.trim().to_ascii_lowercase().as_str(), "1" | "true" | "yes"))
            .unwrap_or(false);

        let server_url = cli_server
            .or(env_server)
            .or(file_cfg.server_url)
            .unwrap_or_default()
            .trim()
            .trim_end_matches('/')
            .to_string();

        let api_key = cli_key
            .or(env_key)
            .or(file_cfg.api_key)
            .unwrap_or_default()
            .trim()
            .to_string();

        let node_id = cli_node
            .or(env_node)
            .or(file_cfg.node_id)
            .unwrap_or_default()
            .trim()
            .to_string();

        let interval_secs = cli_interval
            .or(env_interval)
            .or(file_cfg.interval_secs)
            .unwrap_or(3)
            .clamp(1, 60);

        let ifaces = if !cli_ifaces.is_empty() {
            cli_ifaces
        } else if !env_ifaces.is_empty() {
            env_ifaces
        } else {
            file_cfg.ifaces.unwrap_or_default()
        };

        let disable_ip_probe = cli_disable_ip || env_disable_ip || file_cfg.disable_ip_probe.unwrap_or(false);

        if !dry_run {
            if server_url.is_empty() {
                return Err("missing server URL (--server or YUKIDECK_PROBE_SERVER)".to_string());
            }
            if api_key.is_empty() {
                return Err("missing API key (--key or YUKIDECK_PROBE_KEY)".to_string());
            }
            if node_id.is_empty() {
                return Err("missing node ID (--node or YUKIDECK_PROBE_NODE)".to_string());
            }
        }

        Ok(Self {
            server_url,
            api_key,
            node_id,
            interval_secs,
            ifaces,
            disable_ip_probe,
            once,
            dry_run,
        })
    }
}

fn print_usage() {
    println!(
        "yukideck-probe {PROBE_VERSION} - One-way lightweight Linux server probe\n\
        \n\
        USAGE:\n\
          yukideck-probe --server <URL> --node <NODE_ID> --key <API_KEY> [OPTIONS]\n\
        \n\
        OPTIONS:\n\
          -c, --config <PATH>       Optional TOML config file (env: YUKIDECK_PROBE_CONFIG)\n\
          -s, --server <URL>        YukiDeck base URL (env: YUKIDECK_PROBE_SERVER)\n\
          -n, --node <ID>           Target node ID (env: YUKIDECK_PROBE_NODE)\n\
          -k, --key <KEY>           YukiDeck API Key with probe:report (env: YUKIDECK_PROBE_KEY)\n\
          -i, --interval <SECS>     Report interval 1..60s, default 3 (env: YUKIDECK_PROBE_INTERVAL)\n\
              --iface <RULES>       Comma-separated NIC include or -exclude (env: YUKIDECK_PROBE_IFACE)\n\
              --disable-ip-probe    Skip startup/6h public IPv4/IPv6 self-probe\n\
              --once                Collect and send a single report then exit\n\
              --dry-run             Collect once and print JSON to stdout without sending\n\
          -V, --version             Print version\n\
          -h, --help                Print help"
    );
}
