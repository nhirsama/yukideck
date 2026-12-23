use crate::config::{CollectorConfig, ProjectPrivacy};
use crate::context_tiers::{context_tier_suffix, strip_collector_param_tags};
use crate::projects::{strip_worktree_label_suffix, ProjectResolver};
use crate::tools::ToolSidecar;
use anyhow::{anyhow, Result};
use chrono::{DateTime, Duration, Timelike, Utc};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::collections::{BTreeMap, HashMap};
use std::future::Future;
use std::path::Path;
use std::pin::pin;
use std::task::{Context, Poll, RawWaker, RawWakerVTable, Waker};
use tokscale_core::{CostSource, LocalParseOptions, UnifiedMessage};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct IngestSlice {
    pub agent: String,
    pub session_id: String,
    pub hour_bucket: DateTime<Utc>,
    pub model: String,
    pub is_subagent: bool,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub parent_session_id: String,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub provider: String,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub project: String,
    pub input_tokens: i64,
    pub output_tokens: i64,
    pub cache_read_tokens: i64,
    pub cache_write_tokens: i64,
    pub cache_write_1h_tokens: i64,
    pub reasoning_tokens: i64,
    pub max_context_tokens: i64,
    pub reported_cost_usd: f64,
    pub request_count: i32,
    pub tool_call_count: i32,
    #[serde(skip_serializing_if = "BTreeMap::is_empty", default)]
    pub tool_calls: BTreeMap<String, i32>,
    pub first_event_at: DateTime<Utc>,
    pub last_event_at: DateTime<Utc>,
}

impl IngestSlice {
    pub fn slice_key(&self) -> String {
        format!(
            "{}|{}|{}|{}|{}",
            self.agent,
            self.session_id,
            self.hour_bucket.to_rfc3339(),
            self.model,
            if self.is_subagent { "1" } else { "0" }
        )
    }

    pub fn slot_key(&self) -> (String, String, DateTime<Utc>, bool) {
        (
            self.agent.clone(),
            self.session_id.clone(),
            self.hour_bucket,
            self.is_subagent,
        )
    }

    pub fn content_hash(&self) -> String {
        let json = serde_json::to_vec(self).unwrap_or_default();
        let mut h = Sha256::new();
        h.update(&json);
        hex::encode(h.finalize())
    }
}

#[derive(Debug)]
pub struct CollectSummary {
    pub raw_messages: usize,
    pub client_counts: BTreeMap<String, i32>,
    pub slices_by_agent: BTreeMap<String, usize>,
    pub dropped_invalid_ts: usize,
    pub dropped_cutoff: usize,
    pub dropped_missing_fields: usize,
    pub earliest_bucket: Option<DateTime<Utc>>,
    pub latest_bucket: Option<DateTime<Utc>>,
    pub slices: Vec<IngestSlice>,
}

#[derive(Debug, Default)]
pub struct AggregateStats {
    pub dropped_invalid_ts: usize,
    pub dropped_cutoff: usize,
    pub dropped_missing_fields: usize,
}

/// Polls a synchronous future that completes immediately (such as
/// `tokscale_core::parse_local_unified_messages_with_pricing` which contains no `.await` points)
/// without spinning up a Tokio runtime.
fn block_on_ready<F: Future>(fut: F) -> Result<F::Output> {
    fn clone_noop(_: *const ()) -> RawWaker {
        RawWaker::new(std::ptr::null(), &VTABLE)
    }
    fn noop(_: *const ()) {}
    static VTABLE: RawWakerVTable = RawWakerVTable::new(clone_noop, noop, noop, noop);

    let waker = unsafe { Waker::from_raw(RawWaker::new(std::ptr::null(), &VTABLE)) };
    let mut cx = Context::from_waker(&waker);
    let mut pinned = pin!(fut);
    match pinned.as_mut().poll(&mut cx) {
        Poll::Ready(val) => Ok(val),
        Poll::Pending => Err(anyhow!(
            "unexpected async pending state from tokscale-core cached parser"
        )),
    }
}

pub fn collect_slices(
    cfg: &CollectorConfig,
    all_history: bool,
    lookback_override: Option<u64>,
    tool_cache_path: Option<&Path>,
) -> Result<CollectSummary> {
    let home = dirs::home_dir().ok_or_else(|| anyhow!("cannot determine home directory"))?;
    let lookback_hours = lookback_override.unwrap_or(cfg.lookback_hours);

    let cutoff = if all_history {
        None
    } else {
        Some(Utc::now() - Duration::hours(lookback_hours as i64))
    };

    let since = cutoff.map(|dt| (dt - Duration::days(1)).format("%Y-%m-%d").to_string());
    let clients = if cfg.agents.is_empty() {
        None
    } else {
        Some(
            cfg.agents
                .iter()
                .map(|a| normalize_agent_id(a))
                .filter(|a| !a.is_empty())
                .collect(),
        )
    };

    // Use tokscale-core's persistent sharded source-message-cache-v2 + incremental SQLite/JSONL
    // checkpoint rescanning instead of the uncached `parse_local_clients` full-scan entry point.
    // Pass `pricing = None` so no external pricing network requests are made (YukiDeck computes
    // pricing server-side while preserving `ProviderReported` costs).
    let messages = block_on_ready(tokscale_core::parse_local_unified_messages_with_pricing(
        LocalParseOptions {
            home_dir: Some(home.to_string_lossy().to_string()),
            use_env_roots: true,
            clients,
            since,
            until: None,
            year: None,
            scanner_settings: Default::default(),
        },
        None,
    ))?
    .map_err(|e| anyhow!("tokscale-core parse failed: {e}"))?;

    let mut client_counts: BTreeMap<String, i32> = BTreeMap::new();
    for msg in &messages {
        let n = msg.message_count.max(1);
        *client_counts.entry(msg.client.to_string()).or_insert(0) += n;
    }

    let sidecar = ToolSidecar::collect_cached(&home, cutoff, &cfg.agents, tool_cache_path);
    let (slices, stats) = aggregate_messages_with_home(
        &messages,
        cutoff,
        cfg.project_privacy,
        &sidecar,
        Some(&home),
    );

    let mut slices_by_agent = BTreeMap::new();
    let mut earliest_bucket: Option<DateTime<Utc>> = None;
    let mut latest_bucket: Option<DateTime<Utc>> = None;
    for sl in &slices {
        *slices_by_agent.entry(sl.agent.clone()).or_insert(0) += 1;
        earliest_bucket = Some(match earliest_bucket {
            Some(cur) if cur <= sl.hour_bucket => cur,
            _ => sl.hour_bucket,
        });
        latest_bucket = Some(match latest_bucket {
            Some(cur) if cur >= sl.hour_bucket => cur,
            _ => sl.hour_bucket,
        });
    }

    Ok(CollectSummary {
        raw_messages: messages.len(),
        client_counts,
        slices_by_agent,
        dropped_invalid_ts: stats.dropped_invalid_ts,
        dropped_cutoff: stats.dropped_cutoff,
        dropped_missing_fields: stats.dropped_missing_fields,
        earliest_bucket,
        latest_bucket,
        slices,
    })
}

#[cfg(test)]
pub fn aggregate_messages(
    messages: &[UnifiedMessage],
    cutoff: Option<DateTime<Utc>>,
    privacy: ProjectPrivacy,
    sidecar: &ToolSidecar,
) -> Vec<IngestSlice> {
    aggregate_messages_with_stats(messages, cutoff, privacy, sidecar).0
}

fn is_synthetic_non_model(model: &str) -> bool {
    model.eq_ignore_ascii_case("tools/summaries")
}

fn is_fast_service_tier(service_tier: Option<&str>) -> bool {
    service_tier.is_some_and(|tier| {
        let t = tier.trim();
        t.eq_ignore_ascii_case("priority") || t.eq_ignore_ascii_case("fast")
    })
}

fn has_speed_tier_suffix(model: &str) -> bool {
    let lower = model.trim().to_ascii_lowercase();
    lower.ends_with(":fast")
        || lower.ends_with("-fast")
        || lower.ends_with(":ultrafast")
        || lower.ends_with("-ultrafast")
}

#[cfg(test)]
pub fn aggregate_messages_with_stats(
    messages: &[UnifiedMessage],
    cutoff: Option<DateTime<Utc>>,
    privacy: ProjectPrivacy,
    sidecar: &ToolSidecar,
) -> (Vec<IngestSlice>, AggregateStats) {
    aggregate_messages_with_home(messages, cutoff, privacy, sidecar, dirs::home_dir().as_deref())
}

pub fn aggregate_messages_with_home(
    messages: &[UnifiedMessage],
    cutoff: Option<DateTime<Utc>>,
    privacy: ProjectPrivacy,
    sidecar: &ToolSidecar,
    home_dir: Option<&Path>,
) -> (Vec<IngestSlice>, AggregateStats) {
    type Key = (String, String, DateTime<Utc>, String, bool);
    let mut map: BTreeMap<Key, IngestSlice> = BTreeMap::new();
    let mut attached_tools = std::collections::HashSet::<(String, String, DateTime<Utc>)>::new();
    let mut stats = AggregateStats::default();

    let project_resolver = ProjectResolver::from_paths(
        messages
            .iter()
            .filter_map(|m| m.workspace_key.as_deref()),
        home_dir,
    );

    // Build per-(agent, session_id) real-model timelines across all parsed messages (including
    // those slightly before `cutoff`) so Pi's synthetic `tools/summaries` bucket (emitted by
    // tokscale-core for model-less compactions, branch summaries, and toolResult usage) can be
    // attributed to the session's active real model instead of showing up as a fake model.
    let mut session_models: HashMap<(String, String), Vec<(i64, String, String)>> = HashMap::new();
    for msg in messages {
        let Some(ts) = timestamp_to_utc(msg.timestamp) else {
            continue;
        };
        let agent = normalize_agent_id(msg.client.as_str());
        let session_id = msg.session_id.trim();
        let model = msg.model_id.trim();
        if agent.is_empty()
            || session_id.is_empty()
            || model.is_empty()
            || is_synthetic_non_model(model)
            || model.eq_ignore_ascii_case("unknown")
        {
            continue;
        }
        let provider = msg.provider_id.trim().to_ascii_lowercase();
        session_models
            .entry((agent, session_id.to_string()))
            .or_default()
            .push((ts.timestamp_millis(), model.to_string(), provider));
    }
    for timeline in session_models.values_mut() {
        timeline.sort_by_key(|(ts_ms, _, _)| *ts_ms);
    }

    for msg in messages {
        let Some(ts) = timestamp_to_utc(msg.timestamp) else {
            stats.dropped_invalid_ts += 1;
            continue;
        };
        if let Some(min_ts) = cutoff {
            if ts < min_ts {
                stats.dropped_cutoff += 1;
                continue;
            }
        }
        let hour_bucket = ts
            .with_minute(0)
            .and_then(|t| t.with_second(0))
            .and_then(|t| t.with_nanosecond(0))
            .unwrap_or(ts);

        let agent = normalize_agent_id(msg.client.as_str());
        let session_id = msg.session_id.trim().to_string();
        let mut model = msg.model_id.trim().to_string();
        if agent.is_empty() || session_id.is_empty() || model.is_empty() {
            stats.dropped_missing_fields += 1;
            continue;
        }

        let mut provider = msg.provider_id.trim().to_ascii_lowercase();
        if is_synthetic_non_model(&model) {
            if let Some(timeline) = session_models.get(&(agent.clone(), session_id.clone())) {
                let ts_ms = ts.timestamp_millis();
                let idx = timeline.partition_point(|(t, _, _)| *t <= ts_ms);
                let (_, resolved_model, resolved_provider) = if idx > 0 {
                    &timeline[idx - 1]
                } else {
                    &timeline[0]
                };
                model = resolved_model.clone();
                if (provider.is_empty() || provider == agent) && !resolved_provider.is_empty() {
                    provider = resolved_provider.clone();
                }
            } else {
                stats.dropped_missing_fields += 1;
                continue;
            }
        }

        let input = msg.tokens.input.max(0);
        let output = msg.tokens.output.max(0);
        let cache_read = msg.tokens.cache_read.max(0);
        // tokscale-core's cache_write INCLUDES cache_write_1h; split without double counting.
        let cache_write_1h = msg.tokens.cache_write_1h.max(0).min(msg.tokens.cache_write.max(0));
        let cache_write_5m = msg.tokens.cache_write.max(0).saturating_sub(cache_write_1h);
        let reasoning = msg.tokens.reasoning.max(0);
        let turn_context = input
            .saturating_add(cache_read)
            .saturating_add(cache_write_5m)
            .saturating_add(cache_write_1h);

        if is_fast_service_tier(msg.service_tier.as_deref()) && !has_speed_tier_suffix(&model) {
            model.push_str(":fast");
        }
        if let Some(ctx_suffix) = context_tier_suffix(&model, turn_context) {
            model.push_str(ctx_suffix);
        }

        let (sidecar_sub, sidecar_parent) = sidecar
            .lookup_subagent_meta(&agent, &session_id)
            .unwrap_or((false, String::new()));
        let msg_parent = msg
            .parent_session_id
            .as_deref()
            .map(str::trim)
            .filter(|s| !s.is_empty() && *s != session_id.as_str())
            .unwrap_or("")
            .to_string();
        let parent_session_id = if !sidecar_parent.is_empty() {
            sidecar_parent
        } else {
            msg_parent
        };
        let is_subagent = sidecar_sub
            || !parent_session_id.is_empty()
            || msg
                .agent
                .as_deref()
                .map(|a| a.to_ascii_lowercase().contains("subagent"))
                .unwrap_or(false);

        let resolved_project = project_resolver.resolve(
            msg.workspace_key.as_deref(),
            msg.workspace_label.as_deref(),
        );
        let project = sanitize_project(resolved_project.as_deref(), privacy);

        let reqs = msg.message_count.max(1);
        let reported_cost = if msg.cost_source == CostSource::ProviderReported && msg.cost > 0.0 {
            msg.cost
        } else {
            0.0
        };

        let key: Key = (
            agent.clone(),
            session_id.clone(),
            hour_bucket,
            model.clone(),
            is_subagent,
        );
        let entry = map.entry(key).or_insert_with(|| IngestSlice {
            agent: agent.clone(),
            session_id: session_id.clone(),
            hour_bucket,
            model: model.clone(),
            is_subagent,
            parent_session_id: parent_session_id.clone(),
            provider: provider.clone(),
            project: project.clone(),
            input_tokens: 0,
            output_tokens: 0,
            cache_read_tokens: 0,
            cache_write_tokens: 0,
            cache_write_1h_tokens: 0,
            reasoning_tokens: 0,
            max_context_tokens: 0,
            reported_cost_usd: 0.0,
            request_count: 0,
            tool_call_count: 0,
            tool_calls: BTreeMap::new(),
            first_event_at: ts,
            last_event_at: ts,
        });

        entry.input_tokens = entry.input_tokens.saturating_add(input);
        entry.output_tokens = entry.output_tokens.saturating_add(output);
        entry.cache_read_tokens = entry.cache_read_tokens.saturating_add(cache_read);
        entry.cache_write_tokens = entry.cache_write_tokens.saturating_add(cache_write_5m);
        entry.cache_write_1h_tokens = entry.cache_write_1h_tokens.saturating_add(cache_write_1h);
        entry.reasoning_tokens = entry.reasoning_tokens.saturating_add(reasoning);
        if turn_context > entry.max_context_tokens {
            entry.max_context_tokens = turn_context;
        }
        entry.reported_cost_usd += reported_cost;
        entry.request_count = entry.request_count.saturating_add(reqs);
        if ts < entry.first_event_at {
            entry.first_event_at = ts;
        }
        if ts > entry.last_event_at {
            entry.last_event_at = ts;
        }
        if entry.provider.is_empty() && !provider.is_empty() {
            entry.provider = provider;
        }
        if entry.project.is_empty() && !project.is_empty() {
            entry.project = project;
        }
        if entry.parent_session_id.is_empty() && !parent_session_id.is_empty() {
            entry.parent_session_id = parent_session_id;
        }
    }

    // Attach tool_calls per (agent, session_id, hour_bucket):
    // 1) First attach model-specific tool calls directly to matching model slices.
    // 2) Then attach any unattributed or unmatched-model tool calls once to the primary slice
    //    in that bucket (highest request_count), ensuring zero loss and zero double-counting.
    let mut slices: Vec<IngestSlice> = map.into_values().collect();
    slices.sort_by(|a, b| {
        a.hour_bucket
            .cmp(&b.hour_bucket)
            .then_with(|| b.request_count.cmp(&a.request_count))
    });

    let mut consumed_models =
        std::collections::HashSet::<(String, String, DateTime<Utc>, String)>::new();
    for sl in &mut slices {
        let lookup_model = strip_collector_param_tags(&sl.model);
        let matched = if let Some(tools) =
            sidecar.lookup_model_tool_calls(&sl.agent, &sl.session_id, sl.hour_bucket, &sl.model)
        {
            Some((sl.model.clone(), tools))
        } else if lookup_model != sl.model {
            sidecar
                .lookup_model_tool_calls(&sl.agent, &sl.session_id, sl.hour_bucket, lookup_model)
                .map(|tools| (lookup_model.to_string(), tools))
        } else {
            None
        };
        if let Some((matched_model, tools)) = matched {
            let mk = (
                sl.agent.clone(),
                sl.session_id.clone(),
                sl.hour_bucket,
                matched_model,
            );
            if consumed_models.contains(&mk) {
                continue;
            }
            for (name, count) in tools {
                *sl.tool_calls.entry(name.clone()).or_insert(0) += *count;
                sl.tool_call_count += *count;
            }
            consumed_models.insert(mk);
        }
    }

    for sl in &mut slices {
        let tk = (sl.agent.clone(), sl.session_id.clone(), sl.hour_bucket);
        if attached_tools.contains(&tk) {
            continue;
        }
        let remainder =
            sidecar.collect_remaining_tool_calls(&sl.agent, &sl.session_id, sl.hour_bucket, &consumed_models);
        if !remainder.is_empty() {
            for (name, count) in remainder {
                *sl.tool_calls.entry(name).or_insert(0) += count;
                sl.tool_call_count += count;
            }
        }
        attached_tools.insert(tk);
    }

    (slices, stats)
}

pub fn timestamp_to_utc(raw: i64) -> Option<DateTime<Utc>> {
    if raw <= 0 {
        return None;
    }
    if raw > 1_000_000_000_000 {
        DateTime::from_timestamp_millis(raw)
    } else {
        DateTime::from_timestamp(raw, 0)
    }
}

/// Normalizes strictly format-equivalent agent spellings to canonical storage slugs
/// without merging distinct product surfaces (e.g. `antigravity`, `antigravity-cli`,
/// `antigravity-extension`, `kilo` vs `kilocode`, `devin-cli` vs `devin-desktop`).
pub fn normalize_agent_id(raw: &str) -> String {
    let lower = raw.trim().to_ascii_lowercase().replace('_', "-");
    match lower.as_str() {
        "claude-code" => "claude".to_string(),
        "open-code" => "opencode".to_string(),
        "pi-agent" => "pi".to_string(),
        "gemini-cli" => "gemini".to_string(),
        "qwen-code" | "qwen-cli" => "qwen".to_string(),
        "roo-code" => "roocode".to_string(),
        "kilo-code" => "kilocode".to_string(),
        "kilo-cli" => "kilo".to_string(),
        "copilot-cli" | "github-copilot-cli" => "copilot".to_string(),
        "deepseek-harness" => "dsh".to_string(),
        "cursor-ide" => "cursor".to_string(),
        "kimi-cli" => "kimi".to_string(),
        "antigravity-ide-extension" => "antigravity-extension".to_string(),
        _ => lower,
    }
}

/// Human-readable canonical display name for CLI diagnostics (`doctor`), aligned with the backend.
pub fn display_agent_name(id: &str) -> &'static str {
    match id {
        "claude" => "Claude Code",
        "codex" => "Codex",
        "antigravity" => "Antigravity",
        "antigravity-cli" => "Antigravity CLI",
        "antigravity-extension" => "Antigravity IDE Extension",
        "opencode" => "OpenCode",
        "pi" => "Pi Agent",
        "gemini" => "Gemini CLI",
        "qwen" => "Qwen Code",
        "cline" => "Cline",
        "roocode" => "Roo Code",
        "kilocode" => "Kilo Code",
        "kilo" => "Kilo CLI",
        "copilot" => "GitHub Copilot CLI",
        "github-copilot" => "GitHub Copilot",
        "dsh" => "DeepSeek Harness",
        "grok" => "Grok",
        "cursor" => "Cursor",
        "kimi" => "Kimi CLI",
        "devin-cli" => "Devin CLI",
        "devin-desktop" => "Devin Desktop",
        "micode" => "MiMo Code",
        "micode-desktop" => "MiMo Desktop",
        _ => "",
    }
}

/// Groups slices into HTTP batches without splitting any `(agent, session_id, hour_bucket, is_subagent)`
/// slot across two batches, so `force_overwrite` server cleanup always sees every model in a slot.
pub fn chunk_slices_by_slot(
    slices: Vec<IngestSlice>,
    hashes: Vec<(String, String)>,
    max_batch_size: usize,
) -> Vec<(Vec<IngestSlice>, Vec<(String, String)>)> {
    let limit = max_batch_size.max(1);
    let mut paired: Vec<(IngestSlice, (String, String))> =
        slices.into_iter().zip(hashes).collect();
    paired.sort_by(|(a, _), (b, _)| {
        a.agent
            .cmp(&b.agent)
            .then_with(|| a.session_id.cmp(&b.session_id))
            .then_with(|| a.hour_bucket.cmp(&b.hour_bucket))
            .then_with(|| a.is_subagent.cmp(&b.is_subagent))
            .then_with(|| a.model.cmp(&b.model))
    });

    let mut groups: Vec<Vec<(IngestSlice, (String, String))>> = Vec::new();
    for item in paired {
        let same_slot = groups
            .last()
            .and_then(|g| g.first())
            .is_some_and(|(first, _)| first.slot_key() == item.0.slot_key());
        if same_slot {
            groups.last_mut().unwrap().push(item);
        } else {
            groups.push(vec![item]);
        }
    }

    let mut batches: Vec<(Vec<IngestSlice>, Vec<(String, String)>)> = Vec::new();
    let mut cur_slices: Vec<IngestSlice> = Vec::new();
    let mut cur_hashes: Vec<(String, String)> = Vec::new();

    for group in groups {
        if !cur_slices.is_empty() && cur_slices.len() + group.len() > limit {
            batches.push((
                std::mem::take(&mut cur_slices),
                std::mem::take(&mut cur_hashes),
            ));
        }
        for (sl, h) in group {
            cur_slices.push(sl);
            cur_hashes.push(h);
        }
    }
    if !cur_slices.is_empty() {
        batches.push((cur_slices, cur_hashes));
    }
    batches
}

pub fn sanitize_project(raw: Option<&str>, privacy: ProjectPrivacy) -> String {
    let Some(val) = raw.map(str::trim).filter(|s| !s.is_empty()) else {
        return String::new();
    };
    let cleaned = strip_worktree_label_suffix(val);
    if cleaned.is_empty() {
        return String::new();
    }
    match privacy {
        ProjectPrivacy::None => String::new(),
        ProjectPrivacy::Name => {
            let p = Path::new(&cleaned);
            p.file_name()
                .and_then(|s| s.to_str())
                .unwrap_or(&cleaned)
                .trim()
                .to_string()
        }
        ProjectPrivacy::Hash => {
            let mut h = Sha256::new();
            h.update(cleaned.as_bytes());
            let hex = hex::encode(h.finalize());
            format!("proj-{}", &hex[..8])
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokscale_core::{TokenBreakdown, UnifiedMessage};

    fn dummy_msg(ts_ms: i64, cache_write: i64, cache_write_1h: i64) -> UnifiedMessage {
        let mut msg = UnifiedMessage::new(
            "claude",
            "claude-sonnet-4-6-20260514",
            "anthropic",
            "sess-1",
            ts_ms,
            TokenBreakdown {
                input: 1000,
                output: 200,
                cache_read: 5000,
                cache_write,
                cache_write_1h,
                reasoning: 0,
            },
            0.0,
        );
        msg.set_workspace(
            Some("/home/alice/code/yukideck".to_string()),
            Some("yukideck".to_string()),
        );
        msg
    }

    #[test]
    fn test_aggregate_splits_cross_hour_and_cache_write_1h() {
        let t1 = DateTime::parse_from_rfc3339("2026-11-24T15:40:00Z")
            .unwrap()
            .timestamp_millis();
        let t2 = DateTime::parse_from_rfc3339("2026-11-24T15:50:00Z")
            .unwrap()
            .timestamp_millis();
        let t3 = DateTime::parse_from_rfc3339("2026-11-24T16:10:00Z")
            .unwrap()
            .timestamp_millis();

        let msgs = vec![
            dummy_msg(t1, 1000, 300),
            dummy_msg(t2, 500, 0),
            dummy_msg(t3, 200, 200),
        ];
        let slices = aggregate_messages(&msgs, None, ProjectPrivacy::Name, &ToolSidecar::default());
        assert_eq!(slices.len(), 2);

        let h1 = &slices[0];
        assert_eq!(h1.hour_bucket.to_rfc3339(), "2026-11-24T15:00:00+00:00");
        assert_eq!(h1.request_count, 2);
        // 5m = (1000-300) + 500 = 1200, 1h = 300 -> total cache_write remains 1500 (no double counting!)
        assert_eq!(h1.cache_write_tokens, 1200);
        assert_eq!(h1.cache_write_1h_tokens, 300);
        assert_eq!(h1.max_context_tokens, 1000 + 5000 + 1000);
        assert_eq!(h1.project, "yukideck");

        let h2 = &slices[1];
        assert_eq!(h2.hour_bucket.to_rfc3339(), "2026-11-24T16:00:00+00:00");
        assert_eq!(h2.cache_write_tokens, 0);
        assert_eq!(h2.cache_write_1h_tokens, 200);
    }

    #[test]
    fn test_project_privacy_modes() {
        assert_eq!(
            sanitize_project(Some("/home/user/secret/my-repo"), ProjectPrivacy::Name),
            "my-repo"
        );
        assert_eq!(
            sanitize_project(Some("/home/user/secret/my-repo"), ProjectPrivacy::None),
            ""
        );
        let hashed = sanitize_project(Some("/home/user/secret/my-repo"), ProjectPrivacy::Hash);
        assert!(hashed.starts_with("proj-"));
        assert_eq!(hashed.len(), 13);
    }

    #[test]
    fn test_model_attributed_and_fallback_tool_calls() {
        let t1 = DateTime::parse_from_rfc3339("2026-11-25T08:10:00Z")
            .unwrap()
            .timestamp_millis();
        let t2 = DateTime::parse_from_rfc3339("2026-11-25T08:20:00Z")
            .unwrap()
            .timestamp_millis();
        let bucket = DateTime::parse_from_rfc3339("2026-11-25T08:00:00Z")
            .unwrap()
            .with_timezone(&Utc);

        let m_primary_1 = UnifiedMessage::new(
            "opencode",
            "gemini-3.7-flash",
            "google",
            "ses_multi",
            t1,
            TokenBreakdown { input: 100, output: 50, cache_read: 0, cache_write: 0, cache_write_1h: 0, reasoning: 0 },
            0.0,
        );
        let m_primary_2 = UnifiedMessage::new(
            "opencode",
            "gemini-3.7-flash",
            "google",
            "ses_multi",
            t2,
            TokenBreakdown { input: 100, output: 50, cache_read: 0, cache_write: 0, cache_write_1h: 0, reasoning: 0 },
            0.0,
        );
        let m_secondary = UnifiedMessage::new(
            "opencode",
            "gemini-3.7-flash-high",
            "google",
            "ses_multi",
            t2,
            TokenBreakdown { input: 100, output: 50, cache_read: 0, cache_write: 0, cache_write_1h: 0, reasoning: 0 },
            0.0,
        );

        let mut sidecar = ToolSidecar::default();
        sidecar.model_tool_calls.insert(
            ("opencode".into(), "ses_multi".into(), bucket, "gemini-3.7-flash".into()),
            BTreeMap::from([("bash".into(), 3)]),
        );
        sidecar.model_tool_calls.insert(
            ("opencode".into(), "ses_multi".into(), bucket, "gemini-3.7-flash-high".into()),
            BTreeMap::from([("edit".into(), 2)]),
        );
        // Tool from a tokenless assistant row of another model should fall back to primary slice
        sidecar.model_tool_calls.insert(
            ("opencode".into(), "ses_multi".into(), bucket, "unseen-model".into()),
            BTreeMap::from([("read".into(), 1)]),
        );

        let slices = aggregate_messages(
            &[m_primary_1, m_primary_2, m_secondary],
            None,
            ProjectPrivacy::Name,
            &sidecar,
        );
        assert_eq!(slices.len(), 2);
        let primary = slices.iter().find(|s| s.model == "gemini-3.7-flash").unwrap();
        let secondary = slices.iter().find(|s| s.model == "gemini-3.7-flash-high").unwrap();
        assert_eq!(primary.tool_call_count, 4);
        assert_eq!(primary.tool_calls.get("bash"), Some(&3));
        assert_eq!(primary.tool_calls.get("read"), Some(&1));
        assert_eq!(secondary.tool_call_count, 2);
        assert_eq!(secondary.tool_calls.get("edit"), Some(&2));
    }

    #[test]
    fn test_pi_tools_summaries_attributed_to_session_model_and_orphan_dropped() {
        let t_reply_1 = DateTime::parse_from_rfc3339("2026-11-26T10:10:00Z")
            .unwrap()
            .timestamp_millis();
        let t_tool_1 = DateTime::parse_from_rfc3339("2026-11-26T10:20:00Z")
            .unwrap()
            .timestamp_millis();
        let t_reply_2 = DateTime::parse_from_rfc3339("2026-11-26T10:30:00Z")
            .unwrap()
            .timestamp_millis();
        let t_compact = DateTime::parse_from_rfc3339("2026-11-26T11:05:00Z")
            .unwrap()
            .timestamp_millis();
        let cutoff = DateTime::parse_from_rfc3339("2026-11-26T11:00:00Z")
            .unwrap()
            .with_timezone(&Utc);

        let reply_1 = UnifiedMessage::new(
            "pi",
            "claude-sonnet-4-6",
            "anthropic",
            "pi_sess_1",
            t_reply_1,
            TokenBreakdown {
                input: 1000,
                output: 200,
                cache_read: 0,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.0,
        );
        let mut tool_summary = UnifiedMessage::new(
            "pi",
            "tools/summaries",
            "pi",
            "pi_sess_1",
            t_tool_1,
            TokenBreakdown {
                input: 500,
                output: 100,
                cache_read: 0,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.02,
        );
        tool_summary.mark_provider_reported_cost();

        let reply_2 = UnifiedMessage::new(
            "pi",
            "gpt-5.4",
            "openai",
            "pi_sess_1",
            t_reply_2,
            TokenBreakdown {
                input: 2000,
                output: 400,
                cache_read: 0,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.0,
        );
        let mut compaction = UnifiedMessage::new(
            "pi",
            "tools/summaries",
            "pi",
            "pi_sess_1",
            t_compact,
            TokenBreakdown {
                input: 18000,
                output: 600,
                cache_read: 0,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.05,
        );
        compaction.mark_provider_reported_cost();

        // Session containing ONLY tools/summaries (no real model) should be dropped.
        let orphan_summary = UnifiedMessage::new(
            "pi",
            "tools/summaries",
            "pi",
            "pi_sess_orphan",
            t_compact,
            TokenBreakdown {
                input: 100,
                output: 20,
                cache_read: 0,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.0,
        );

        let msgs = vec![reply_1, tool_summary, reply_2, compaction, orphan_summary];

        // Full history: tool_summary folds into claude-sonnet-4-6, compaction attributes to gpt-5.4, orphan dropped.
        let (slices, stats) =
            aggregate_messages_with_stats(&msgs, None, ProjectPrivacy::Name, &ToolSidecar::default());
        assert_eq!(stats.dropped_missing_fields, 1);
        assert!(slices.iter().all(|s| s.model != "tools/summaries"));
        assert_eq!(slices.len(), 3);

        let sonnet = slices
            .iter()
            .find(|s| s.model == "claude-sonnet-4-6")
            .expect("claude-sonnet-4-6 slice");
        assert_eq!(sonnet.input_tokens, 1500);
        assert_eq!(sonnet.output_tokens, 300);
        assert_eq!(sonnet.request_count, 2);
        assert!((sonnet.reported_cost_usd - 0.02).abs() < 1e-9);
        assert_eq!(sonnet.provider, "anthropic");

        let compact_slice = slices
            .iter()
            .find(|s| s.hour_bucket.to_rfc3339() == "2026-11-26T11:00:00+00:00")
            .expect("compaction slice in 11:00 bucket");
        assert_eq!(compact_slice.model, "gpt-5.4");
        assert_eq!(compact_slice.provider, "openai");
        assert_eq!(compact_slice.input_tokens, 18000);
        assert!((compact_slice.reported_cost_usd - 0.05).abs() < 1e-9);

        // Incremental cutoff at 11:00: reply_2 (at 10:30) is before cutoff, yet compaction at 11:05
        // still resolves to gpt-5.4 from the pre-cutoff timeline.
        let (inc_slices, inc_stats) = aggregate_messages_with_stats(
            &msgs,
            Some(cutoff),
            ProjectPrivacy::Name,
            &ToolSidecar::default(),
        );
        assert_eq!(inc_stats.dropped_cutoff, 3);
        assert_eq!(inc_stats.dropped_missing_fields, 1);
        assert_eq!(inc_slices.len(), 1);
        assert_eq!(inc_slices[0].model, "gpt-5.4");
        assert_eq!(inc_slices[0].provider, "openai");
    }

    #[test]
    fn test_codex_fast_service_tier_splits_slice_with_fast_suffix() {
        let t1 = DateTime::parse_from_rfc3339("2026-11-27T08:10:00Z")
            .unwrap()
            .timestamp_millis();
        let t2 = DateTime::parse_from_rfc3339("2026-11-27T08:20:00Z")
            .unwrap()
            .timestamp_millis();
        let t3 = DateTime::parse_from_rfc3339("2026-11-27T08:30:00Z")
            .unwrap()
            .timestamp_millis();

        let std_msg = UnifiedMessage::new(
            "codex",
            "gpt-5.4",
            "openai",
            "rollout-1",
            t1,
            TokenBreakdown {
                input: 1000,
                output: 200,
                cache_read: 0,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.0,
        );
        let mut priority_msg = UnifiedMessage::new(
            "codex",
            "gpt-5.4",
            "openai",
            "rollout-1",
            t2,
            TokenBreakdown {
                input: 3000,
                output: 500,
                cache_read: 0,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.0,
        );
        priority_msg.service_tier = Some("priority".into());

        // Already-suffixed model should not receive a duplicate `:fast` suffix.
        let mut already_fast = UnifiedMessage::new(
            "codex",
            "gpt-5.4-fast",
            "openai",
            "rollout-1",
            t3,
            TokenBreakdown {
                input: 400,
                output: 100,
                cache_read: 0,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.0,
        );
        already_fast.service_tier = Some("fast".into());

        let slices = aggregate_messages(
            &[std_msg, priority_msg, already_fast],
            None,
            ProjectPrivacy::Name,
            &ToolSidecar::default(),
        );
        assert_eq!(slices.len(), 3);
        let s_std = slices.iter().find(|s| s.model == "gpt-5.4").expect("standard slice");
        let s_fast = slices.iter().find(|s| s.model == "gpt-5.4:fast").expect("priority slice");
        let s_named = slices.iter().find(|s| s.model == "gpt-5.4-fast").expect("already fast slice");
        assert_eq!(s_std.input_tokens, 1000);
        assert_eq!(s_fast.input_tokens, 3000);
        assert_eq!(s_named.input_tokens, 400);
    }

    #[test]
    fn test_long_context_tier_splits_and_stacks_with_fast() {
        let t1 = DateTime::parse_from_rfc3339("2026-11-28T09:10:00Z")
            .unwrap()
            .timestamp_millis();
        let t2 = DateTime::parse_from_rfc3339("2026-11-28T09:20:00Z")
            .unwrap()
            .timestamp_millis();
        let t3 = DateTime::parse_from_rfc3339("2026-11-28T09:30:00Z")
            .unwrap()
            .timestamp_millis();

        let short_msg = UnifiedMessage::new(
            "codex",
            "gpt-5.4",
            "openai",
            "sess-ctx",
            t1,
            TokenBreakdown {
                input: 10_000,
                output: 500,
                cache_read: 100_000,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.0,
        );
        let long_msg = UnifiedMessage::new(
            "codex",
            "gpt-5.4",
            "openai",
            "sess-ctx",
            t2,
            TokenBreakdown {
                input: 10_000,
                output: 800,
                cache_read: 270_000,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.0,
        );
        let mut long_fast_msg = UnifiedMessage::new(
            "codex",
            "gpt-5.4",
            "openai",
            "sess-ctx",
            t3,
            TokenBreakdown {
                input: 20_000,
                output: 1000,
                cache_read: 280_000,
                cache_write: 0,
                cache_write_1h: 0,
                reasoning: 0,
            },
            0.0,
        );
        long_fast_msg.service_tier = Some("priority".into());

        let slices = aggregate_messages(
            &[short_msg, long_msg, long_fast_msg],
            None,
            ProjectPrivacy::Name,
            &ToolSidecar::default(),
        );
        assert_eq!(slices.len(), 3);
        assert!(slices.iter().any(|s| s.model == "gpt-5.4" && s.request_count == 1));
        assert!(slices.iter().any(|s| s.model == "gpt-5.4:ctx>272k" && s.request_count == 1));
        assert!(slices.iter().any(|s| s.model == "gpt-5.4:fast:ctx>272k" && s.request_count == 1));
    }

    #[test]
    fn test_agent_id_normalization_preserves_distinct_surfaces() {
        assert_eq!(normalize_agent_id("antigravity"), "antigravity");
        assert_eq!(normalize_agent_id("antigravity-cli"), "antigravity-cli");
        assert_eq!(normalize_agent_id("antigravity_cli"), "antigravity-cli");
        assert_eq!(normalize_agent_id("antigravity-extension"), "antigravity-extension");
        assert_eq!(normalize_agent_id("claude_code"), "claude");
        assert_eq!(normalize_agent_id("pi_agent"), "pi");
        assert_eq!(normalize_agent_id("deepseek_harness"), "dsh");
        assert_eq!(normalize_agent_id("kilo-cli"), "kilo");
        assert_eq!(normalize_agent_id("kilo-code"), "kilocode");
        assert_eq!(normalize_agent_id("devin-cli"), "devin-cli");
        assert_eq!(normalize_agent_id("devin-desktop"), "devin-desktop");
    }

    #[test]
    fn test_chunk_slices_by_slot_never_splits_same_hour_slot() {
        let t = DateTime::parse_from_rfc3339("2026-11-28T09:00:00Z")
            .unwrap()
            .with_timezone(&Utc);
        let mk = |sess: &str, model: &str| IngestSlice {
            agent: "codex".into(),
            session_id: sess.into(),
            hour_bucket: t,
            model: model.into(),
            is_subagent: false,
            parent_session_id: String::new(),
            provider: "openai".into(),
            project: "yukideck".into(),
            input_tokens: 1,
            output_tokens: 1,
            cache_read_tokens: 0,
            cache_write_tokens: 0,
            cache_write_1h_tokens: 0,
            reasoning_tokens: 0,
            max_context_tokens: 1,
            reported_cost_usd: 0.0,
            request_count: 1,
            tool_call_count: 0,
            tool_calls: BTreeMap::new(),
            first_event_at: t,
            last_event_at: t,
        };
        let slices = vec![
            mk("s1", "gpt-5.4"),
            mk("s2", "gpt-5.4"),
            mk("s2", "gpt-5.4:ctx>272k"),
            mk("s3", "gpt-5.4"),
        ];
        let hashes: Vec<_> = slices
            .iter()
            .map(|s| (s.slice_key(), s.content_hash()))
            .collect();
        let batches = chunk_slices_by_slot(slices, hashes, 2);
        assert_eq!(batches.len(), 3);
        assert_eq!(batches[0].0.len(), 1);
        assert_eq!(batches[1].0.len(), 2);
        assert_eq!(batches[1].0[0].session_id, "s2");
        assert_eq!(batches[1].0[1].session_id, "s2");
        assert_eq!(batches[2].0.len(), 1);
    }

    #[test]
    fn test_antigravity_subagent_meta_attaches_parent_and_legacy_fallback() {
        let ts = DateTime::parse_from_rfc3339("2026-12-23T18:10:00Z")
            .unwrap()
            .timestamp_millis();
        let make_msg = |client: &str, sid: &str| {
            UnifiedMessage::new(
                client,
                "gemini-3.5-flash-high",
                "google",
                sid,
                ts,
                TokenBreakdown {
                    input: 1000,
                    output: 200,
                    cache_read: 500,
                    cache_write: 0,
                    cache_write_1h: 0,
                    reasoning: 50,
                },
                0.0,
            )
        };

        let mut sidecar = ToolSidecar::default();
        sidecar.subagent_meta.insert(
            ("antigravity-cli".into(), "sub-cli".into()),
            (true, "root-cli".into()),
        );
        sidecar.subagent_meta.insert(
            ("antigravity-extension".into(), "sub-ext".into()),
            (true, "root-ext".into()),
        );

        let slices = aggregate_messages(
            &[
                make_msg("antigravity-cli", "root-cli"),
                make_msg("antigravity-cli", "sub-cli"),
                make_msg("antigravity", "sub-ext"),
            ],
            None,
            ProjectPrivacy::Name,
            &sidecar,
        );
        assert_eq!(slices.len(), 3);

        let root_cli = slices.iter().find(|s| s.session_id == "root-cli").unwrap();
        assert!(!root_cli.is_subagent);
        assert!(root_cli.parent_session_id.is_empty());

        let sub_cli = slices.iter().find(|s| s.session_id == "sub-cli").unwrap();
        assert!(sub_cli.is_subagent);
        assert_eq!(sub_cli.parent_session_id, "root-cli");

        let sub_legacy = slices.iter().find(|s| s.session_id == "sub-ext").unwrap();
        assert!(sub_legacy.is_subagent);
        assert_eq!(sub_legacy.parent_session_id, "root-ext");
    }
}
