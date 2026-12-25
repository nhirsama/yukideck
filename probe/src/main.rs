mod client;
mod config;
mod disk;
mod network;
mod sensors;
mod system;

use client::{ProbeClient, ReportPayload, SendOutcome};
use config::{ProbeConfig, PROBE_VERSION};
use disk::collect_disks;
use network::{probe_endpoints_once, EndpointProber, NetworkSampler};
use sensors::SensorSampler;
use std::sync::atomic::{AtomicBool, Ordering};
use std::thread;
use std::time::{Duration, Instant};
use system::{collect_system_info, read_physical_memory, read_uptime_seconds, CpuSampler};

static STOP_REQUESTED: AtomicBool = AtomicBool::new(false);

extern "C" fn handle_signal(_sig: libc::c_int) {
    STOP_REQUESTED.store(true, Ordering::SeqCst);
}

fn install_signal_handlers() {
    unsafe {
        libc::signal(libc::SIGINT, handle_signal as libc::sighandler_t);
        libc::signal(libc::SIGTERM, handle_signal as libc::sighandler_t);
    }
}

fn main() {
    install_signal_handlers();

    let cfg = match ProbeConfig::parse() {
        Ok(c) => c,
        Err(e) => {
            eprintln!("error: {e}");
            std::process::exit(2);
        }
    };

    let mut cpu_sampler = CpuSampler::new();
    let mut net_sampler = NetworkSampler::new(&cfg.ifaces);
    let mut sensor_sampler = SensorSampler::new();

    if cfg.dry_run || cfg.once {
        // Brief 500ms warm-up so CPU%, network bps, and RAPL delta have real non-zero intervals.
        thread::sleep(Duration::from_millis(500));
        let payload = ReportPayload {
            agent_version: PROBE_VERSION,
            uptime_seconds: read_uptime_seconds(),
            system: Some(collect_system_info()),
            endpoints: Some(probe_endpoints_once(cfg.disable_ip_probe)),
            cpu: cpu_sampler.sample(),
            memory: read_physical_memory(),
            disk: collect_disks(),
            network: net_sampler.sample(),
            sensors: sensor_sampler.sample(),
        };
        if cfg.dry_run {
            println!("{}", serde_json::to_string_pretty(&payload).unwrap());
            return;
        }
        let client = ProbeClient::new(&cfg);
        match client.send(&payload) {
            SendOutcome::Ok => return,
            SendOutcome::AuthFatal(code, msg) => {
                eprintln!("auth rejected (HTTP {code}): {msg}");
                std::process::exit(1);
            }
            SendOutcome::Transient(msg) => {
                eprintln!("report failed: {msg}");
                std::process::exit(1);
            }
        }
    }

    let client = ProbeClient::new(&cfg);
    let ep_prober = EndpointProber::start(cfg.disable_ip_probe);
    let interval = Duration::from_secs(cfg.interval_secs);

    let mut last_system_sent: Option<Instant> = None;
    let mut last_disk_collected: Option<Instant> = None;
    let mut cached_disk = collect_disks();
    let mut last_ep_version: u64 = 0;
    let mut consecutive_errors: u32 = 0;

    // Short initial pause for first CPU/Net delta
    sleep_interruptible(Duration::from_millis(500));

    while !STOP_REQUESTED.load(Ordering::SeqCst) {
        let tick_start = Instant::now();

        // Refresh static system info on first tick and every 60s (only mark sent after HTTP 200)
        let include_system = last_system_sent
            .map(|t| t.elapsed() >= Duration::from_secs(60))
            .unwrap_or(true);
        let system_info = if include_system {
            Some(collect_system_info())
        } else {
            None
        };

        // Refresh physical disk usage + drive temps every 15s (or immediately on first tick)
        if last_disk_collected
            .map(|t| t.elapsed() >= Duration::from_secs(15))
            .unwrap_or(true)
        {
            cached_disk = collect_disks();
            last_disk_collected = Some(tick_start);
        }

        // Attach public IPv4/IPv6 whenever discovered or refreshed by background prober
        let (ep_val, ep_ver) = ep_prober.snapshot();
        let endpoints = if (ep_ver > last_ep_version || include_system) && ep_ver > 0 {
            Some(ep_val)
        } else {
            None
        };

        let payload = ReportPayload {
            agent_version: PROBE_VERSION,
            uptime_seconds: read_uptime_seconds(),
            system: system_info,
            endpoints,
            cpu: cpu_sampler.sample(),
            memory: read_physical_memory(),
            disk: cached_disk.clone(),
            network: net_sampler.sample(),
            sensors: sensor_sampler.sample(),
        };

        match client.send(&payload) {
            SendOutcome::Ok => {
                if include_system {
                    last_system_sent = Some(tick_start);
                }
                if ep_ver > 0 {
                    last_ep_version = ep_ver;
                }
                if consecutive_errors > 0 {
                    eprintln!("reconnected to server after {consecutive_errors} failed attempts");
                    consecutive_errors = 0;
                }
            }
            SendOutcome::AuthFatal(code, msg) => {
                eprintln!("fatal auth/permission error (HTTP {code}): {msg}");
                consecutive_errors = consecutive_errors.saturating_add(1);
                // Slow down significantly on auth errors without crashing systemd restart loops
                sleep_interruptible(Duration::from_secs(30));
                continue;
            }
            SendOutcome::Transient(msg) => {
                consecutive_errors = consecutive_errors.saturating_add(1);
                if consecutive_errors == 1 || consecutive_errors % 10 == 0 {
                    eprintln!("report error (attempt {consecutive_errors}): {msg}");
                }
            }
        }

        let elapsed = tick_start.elapsed();
        if let Some(rem) = interval.checked_sub(elapsed) {
            sleep_interruptible(rem);
        }
    }
}

fn sleep_interruptible(dur: Duration) {
    let deadline = Instant::now() + dur;
    while !STOP_REQUESTED.load(Ordering::SeqCst) {
        let now = Instant::now();
        if now >= deadline {
            break;
        }
        let step = (deadline - now).min(Duration::from_millis(200));
        thread::sleep(step);
    }
}
