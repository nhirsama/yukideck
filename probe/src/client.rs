use crate::config::{ProbeConfig, PROBE_VERSION};
use crate::disk::ReportDisk;
use crate::network::{ReportEndpoints, ReportNetwork};
use crate::sensors::SensorSnapshot;
use crate::system::{ReportCPU, ReportMemory, ReportSystem};
use flate2::write::GzEncoder;
use flate2::Compression;
use serde::Serialize;
use std::io::Write;
use std::time::Duration;

#[derive(Debug, Serialize)]
pub struct ReportPayload {
    pub agent_version: &'static str,
    pub uptime_seconds: u64,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub system: Option<ReportSystem>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub endpoints: Option<ReportEndpoints>,
    pub cpu: ReportCPU,
    pub memory: ReportMemory,
    pub disk: ReportDisk,
    pub network: ReportNetwork,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub sensors: Option<SensorSnapshot>,
}

pub enum SendOutcome {
    Ok,
    AuthFatal(u16, String),
    Transient(String),
}

pub struct ProbeClient {
    agent: ureq::Agent,
    endpoint: String,
    auth_header: String,
}

impl ProbeClient {
    pub fn new(cfg: &ProbeConfig) -> Self {
        let agent = ureq::AgentBuilder::new()
            .timeout_connect(Duration::from_secs(5))
            .timeout_read(Duration::from_secs(10))
            .timeout_write(Duration::from_secs(5))
            .user_agent(&format!("yukideck-probe/{PROBE_VERSION}"))
            .build();
        let endpoint = match &cfg.node_id {
            Some(id) if !id.is_empty() => format!("{}/api/v1/probe/nodes/{}/report", cfg.server_url, id),
            _ => format!("{}/api/v1/probe/report", cfg.server_url),
        };
        let auth_header = format!("Bearer {}", cfg.api_key);
        Self {
            agent,
            endpoint,
            auth_header,
        }
    }

    pub fn send(&self, payload: &ReportPayload) -> SendOutcome {
        let json_bytes = match serde_json::to_vec(payload) {
            Ok(b) => b,
            Err(e) => return SendOutcome::Transient(format!("serialize failed: {e}")),
        };
        let mut gz = GzEncoder::new(Vec::with_capacity(json_bytes.len()), Compression::fast());
        if let Err(e) = gz.write_all(&json_bytes) {
            return SendOutcome::Transient(format!("gzip write failed: {e}"));
        }
        let body = match gz.finish() {
            Ok(b) => b,
            Err(e) => return SendOutcome::Transient(format!("gzip finish failed: {e}")),
        };

        match self
            .agent
            .post(&self.endpoint)
            .set("Authorization", &self.auth_header)
            .set("Content-Type", "application/json")
            .set("Content-Encoding", "gzip")
            .send_bytes(&body)
        {
            Ok(_) => SendOutcome::Ok,
            Err(ureq::Error::Status(code, resp)) => {
                let text = resp.into_string().unwrap_or_default();
                if matches!(code, 401 | 403) {
                    SendOutcome::AuthFatal(code, text)
                } else {
                    SendOutcome::Transient(format!("HTTP {code}: {text}"))
                }
            }
            Err(ureq::Error::Transport(t)) => SendOutcome::Transient(t.to_string()),
        }
    }
}
