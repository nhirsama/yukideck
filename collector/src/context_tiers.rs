//! Model-aware long-context tier tagging.
//!
//! When a single API turn's prompt context (`input + cache_read + cache_write_5m + cache_write_1h`)
//! crosses a model's published long-context billing threshold (e.g. >272K for GPT-5.4+/GPT-6,
//! >200K for Gemini Pro / Grok 4.x, >100K for Claude Haiku 5.5, >256K for Qwen 3.6/3.7 Plus,
//! >512K for MiniMax M3), appends a canonical `:ctx>...` parameter suffix to the slice's model
//! name so normal turns and long-context turns aggregate cleanly into separate billing slices
//! without altering the database schema.

const DOT_CHANNEL_PREFIXES: [&str; 10] = [
    "us.anthropic.",
    "eu.anthropic.",
    "apac.anthropic.",
    "global.anthropic.",
    "anthropic.",
    "us.openai.",
    "eu.openai.",
    "apac.openai.",
    "global.openai.",
    "openai.",
];

const IGNORED_COLON_TAGS: [&str; 9] = [
    ":ultrafast",
    ":fast",
    ":free",
    ":beta",
    ":extended",
    ":thinking",
    ":exacto",
    ":floor",
    ":nitro",
];

struct ContextTierRule {
    /// Strict lower bound (`turn_context > min_exclusive_tokens` triggers this tier).
    /// Checked from highest threshold down to lowest.
    min_exclusive_tokens: i64,
    suffix: &'static str,
}

const TIER_272K: &[ContextTierRule] = &[ContextTierRule {
    min_exclusive_tokens: 272_000,
    suffix: ":ctx>272k",
}];

const TIER_200K_EXCLUSIVE: &[ContextTierRule] = &[ContextTierRule {
    min_exclusive_tokens: 200_000,
    suffix: ":ctx>200k",
}];

// Grok 4.x long-context starts at 200,000 inclusive (`> 199_999`).
const TIER_200K_INCLUSIVE: &[ContextTierRule] = &[ContextTierRule {
    min_exclusive_tokens: 199_999,
    suffix: ":ctx>200k",
}];

const TIER_128K: &[ContextTierRule] = &[ContextTierRule {
    min_exclusive_tokens: 128_000,
    suffix: ":ctx>128k",
}];

const TIER_100K: &[ContextTierRule] = &[ContextTierRule {
    min_exclusive_tokens: 100_000,
    suffix: ":ctx>100k",
}];

const TIER_256K: &[ContextTierRule] = &[ContextTierRule {
    min_exclusive_tokens: 256_000,
    suffix: ":ctx>256k",
}];

const TIER_512K: &[ContextTierRule] = &[ContextTierRule {
    min_exclusive_tokens: 512_000,
    suffix: ":ctx>512k",
}];

const TIER_QWEN_FLASH: &[ContextTierRule] = &[
    ContextTierRule {
        min_exclusive_tokens: 256_000,
        suffix: ":ctx>256k",
    },
    ContextTierRule {
        min_exclusive_tokens: 32_000,
        suffix: ":ctx>32k",
    },
];

const TIER_DOUBAO_SEED: &[ContextTierRule] = &[
    ContextTierRule {
        min_exclusive_tokens: 128_000,
        suffix: ":ctx>128k",
    },
    ContextTierRule {
        min_exclusive_tokens: 32_000,
        suffix: ":ctx>32k",
    },
];

/// Returns the `:ctx>...` suffix for a single turn if `model` has tiered long-context pricing
/// and `turn_context` exceeds a tier boundary. Returns `None` for standard turns or flat-rate models.
pub fn context_tier_suffix(raw_model: &str, turn_context: i64) -> Option<&'static str> {
    if turn_context <= 32_000 || has_context_tier_suffix(raw_model) {
        return None;
    }
    let norm = normalize_for_tier_lookup(raw_model);
    if norm.is_empty() {
        return None;
    }
    let rules = rules_for_model(&norm)?;
    for rule in rules {
        if turn_context > rule.min_exclusive_tokens {
            return Some(rule.suffix);
        }
    }
    None
}

/// Returns true if the model string already carries a `:ctx>...` parameter suffix.
pub fn has_context_tier_suffix(model: &str) -> bool {
    let lower = model.trim().to_ascii_lowercase();
    lower.contains(":ctx>")
}

/// Strips trailing collector parameter tags (`:fast`, `:ultrafast`, `:ctx>...`) so tool-call
/// sidecar lookups keyed by raw transcript model still match tagged slices.
pub fn strip_collector_param_tags(model: &str) -> &str {
    let mut s = model.trim();
    loop {
        if let Some(idx) = s.rfind(":ctx>") {
            let suffix = &s[idx + 5..];
            if is_ctx_magnitude(suffix) {
                s = &s[..idx];
                continue;
            }
        }
        let lower = s.to_ascii_lowercase();
        if lower.ends_with(":ultrafast") {
            s = &s[..s.len() - ":ultrafast".len()];
            continue;
        }
        if lower.ends_with(":fast") {
            s = &s[..s.len() - ":fast".len()];
            continue;
        }
        break;
    }
    s
}

fn is_ctx_magnitude(s: &str) -> bool {
    let bytes = s.as_bytes();
    if bytes.len() < 2 {
        return false;
    }
    let last = bytes[bytes.len() - 1];
    if !matches!(last, b'k' | b'K' | b'm' | b'M') {
        return false;
    }
    bytes[..bytes.len() - 1].iter().all(|b| b.is_ascii_digit())
}

fn rules_for_model(m: &str) -> Option<&'static [ContextTierRule]> {
    // OpenAI 272K bracket models (exclude mini/nano/cyber/rosalind/5.5-pro)
    if matches_exact_or_variant(m, "gpt-5.4")
        || matches_exact_or_variant(m, "gpt-5.4-pro")
        || matches_exact_or_variant(m, "gpt-5.5")
        || matches_exact_or_variant(m, "gpt-5.6")
        || matches_exact_or_variant(m, "gpt-5.6-sol")
        || matches_exact_or_variant(m, "gpt-5.6-terra")
        || matches_exact_or_variant(m, "gpt-5.6-luna")
        || matches_exact_or_variant(m, "gpt-6-astra")
        || matches_exact_or_variant(m, "gpt-6-sol")
        || matches_exact_or_variant(m, "gpt-6-luna")
        || matches_exact_or_variant(m, "gpt-6.1-sol")
        || matches_exact_or_variant(m, "gpt-6.1-terra")
        || matches_exact_or_variant(m, "gpt-6.2-sol")
        || matches_exact_or_variant(m, "gpt-6.2-astra")
        || matches_exact_or_variant(m, "gpt-6.3-astra")
        || m == "gpt-astra-latest"
        || m == "gpt-sol-latest"
        || m == "gpt-terra-latest"
        || m == "gpt-luna-latest"
    {
        return Some(TIER_272K);
    }

    // Anthropic Claude Haiku 5.5 (>100K)
    if m.starts_with("claude-haiku-5.5")
        || m.starts_with("claude-haiku-5-5")
        || m.starts_with("claude-5.5-haiku")
        || m.starts_with("claude-5-5-haiku")
        || m == "claude-haiku-5"
        || m == "claude-5-haiku"
        || m == "claude-haiku-latest"
    {
        return Some(TIER_100K);
    }

    // Google Gemini 2.5 Pro / 3 Pro / 3.1 Pro (>200K) & Gemini 1.5 (>128K)
    if m.starts_with("gemini-2.5-pro")
        || m.starts_with("gemini-3-pro")
        || m.starts_with("gemini-3.1-pro")
    {
        return Some(TIER_200K_EXCLUSIVE);
    }
    if m.starts_with("gemini-1.5-pro") || m.starts_with("gemini-1.5-flash") {
        return Some(TIER_128K);
    }

    // xAI Grok 4.20 / 4.3 / 4.5 / 4.6 / 4.7 / build (>=200K)
    if m.starts_with("grok-4.20")
        || m.starts_with("grok-4.3")
        || m.starts_with("grok-4.5")
        || m.starts_with("grok-4.6")
        || m.starts_with("grok-4.7")
        || m.starts_with("grok-build")
    {
        return Some(TIER_200K_INCLUSIVE);
    }

    // Alibaba Qwen 3.6/3.7 Plus (>256K) & 3.7 Flash (>32K / >256K)
    if m.starts_with("qwen3.6-plus") || m.starts_with("qwen3.7-plus") {
        return Some(TIER_256K);
    }
    if m.starts_with("qwen3.7-flash") {
        return Some(TIER_QWEN_FLASH);
    }

    // MiniMax M3 (>512K; exclude M3.1 flash)
    if m == "minimax-m3" || m.starts_with("minimax-m3-") {
        return Some(TIER_512K);
    }

    // Doubao Seed 2.0 Code (>32K / >128K)
    if m.starts_with("doubao-seed-2.0-code") {
        return Some(TIER_DOUBAO_SEED);
    }

    None
}

/// Matches an exact model or a non-sub-model variant (e.g. `gpt-5.4` matches `gpt-5.4` and
/// `gpt-5.4-preview`, but NOT `gpt-5.4-mini`, `gpt-5.4-nano`, `gpt-5.4-pro`, `gpt-5.5-cyber`).
fn matches_exact_or_variant(model: &str, base: &str) -> bool {
    if model == base {
        return true;
    }
    let Some(rest) = model.strip_prefix(base) else {
        return false;
    };
    let Some(suffix) = rest.strip_prefix('-') else {
        return false;
    };
    // Distinct sub-models under the same version prefix have separate pricing rules.
    !matches!(
        suffix,
        "mini" | "nano" | "pro" | "cyber" | "sol" | "terra" | "luna" | "astra" | "rosalind" | "chat" | "codex"
    ) && !suffix.starts_with("mini-")
        && !suffix.starts_with("nano-")
        && !suffix.starts_with("pro-")
        && !suffix.starts_with("cyber-")
        && !suffix.starts_with("codex-")
}

fn normalize_for_tier_lookup(raw: &str) -> String {
    let mut s = raw.trim().to_ascii_lowercase();
    while s.ends_with('/') {
        s.pop();
    }
    if let Some(idx) = s.rfind('/') {
        if idx + 1 < s.len() {
            s = s[idx + 1..].to_string();
        }
    }
    loop {
        let mut stripped = false;
        for pfx in DOT_CHANNEL_PREFIXES {
            if let Some(rest) = s.strip_prefix(pfx) {
                s = rest.to_string();
                stripped = true;
                break;
            }
        }
        if !stripped {
            break;
        }
    }

    loop {
        let before = s.len();
        if let Some(idx) = s.rfind(":ctx>") {
            if is_ctx_magnitude(&s[idx + 5..]) {
                s.truncate(idx);
            }
        }
        for tag in IGNORED_COLON_TAGS {
            if let Some(rest) = s.strip_suffix(tag) {
                s = rest.to_string();
            }
        }
        if let Some(rest) = strip_trailing_date_or_version(&s) {
            s = rest.to_string();
        }
        // Strip `-ultrafast` / `-fast` when not a native fast model like `grok-4-fast`
        if !s.starts_with("grok-") {
            if let Some(rest) = s.strip_suffix("-ultrafast") {
                if !rest.is_empty() {
                    s = rest.to_string();
                }
            } else if let Some(rest) = s.strip_suffix("-fast") {
                if !rest.is_empty() {
                    s = rest.to_string();
                }
            }
        }
        if s.len() == before {
            break;
        }
    }
    s
}

/// Strips `-YYYYMMDD`, `@YYYYMMDD`, `-YYYY-MM-DD`, `@YYYY-MM-DD`, or `-vN:M` suffixes.
fn strip_trailing_date_or_version(s: &str) -> Option<&str> {
    let bytes = s.as_bytes();
    // -YYYY-MM-DD or @YYYY-MM-DD (11 bytes)
    if bytes.len() > 11 {
        let sep = bytes[bytes.len() - 11];
        let tail = &bytes[bytes.len() - 10..];
        if (sep == b'-' || sep == b'@')
            && tail[0] == b'2'
            && tail[1] == b'0'
            && tail[2].is_ascii_digit()
            && tail[3].is_ascii_digit()
            && tail[4] == b'-'
            && tail[5].is_ascii_digit()
            && tail[6].is_ascii_digit()
            && tail[7] == b'-'
            && tail[8].is_ascii_digit()
            && tail[9].is_ascii_digit()
        {
            return Some(&s[..bytes.len() - 11]);
        }
    }
    // -YYYYMMDD or @YYYYMMDD (9 bytes)
    if bytes.len() > 9 {
        let sep = bytes[bytes.len() - 9];
        let tail = &bytes[bytes.len() - 8..];
        if (sep == b'-' || sep == b'@')
            && tail[0] == b'2'
            && tail[1] == b'0'
            && tail[2..8].iter().all(|b| b.is_ascii_digit())
        {
            return Some(&s[..bytes.len() - 9]);
        }
    }
    // -vN:M (e.g. Bedrock `-v1:0`)
    if let Some(v_idx) = s.rfind("-v") {
        let tail = &s[v_idx + 2..];
        if let Some((maj, min)) = tail.split_once(':') {
            if !maj.is_empty()
                && !min.is_empty()
                && maj.bytes().all(|b| b.is_ascii_digit())
                && min.bytes().all(|b| b.is_ascii_digit())
            {
                return Some(&s[..v_idx]);
            }
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_gpt_272k_tier_and_submodel_exclusions() {
        assert_eq!(context_tier_suffix("gpt-5.4", 272_000), None);
        assert_eq!(context_tier_suffix("gpt-5.4", 272_001), Some(":ctx>272k"));
        assert_eq!(
            context_tier_suffix("openai/gpt-5.4-2026-03-05:fast", 300_000),
            Some(":ctx>272k")
        );
        assert_eq!(context_tier_suffix("gpt-5.4-pro", 300_000), Some(":ctx>272k"));
        assert_eq!(context_tier_suffix("gpt-5.4-mini", 300_000), None);
        assert_eq!(context_tier_suffix("gpt-5.4-nano", 300_000), None);
        assert_eq!(context_tier_suffix("gpt-5.5-pro", 300_000), None);
        assert_eq!(context_tier_suffix("gpt-5.6-cyber", 300_000), None);
        assert_eq!(context_tier_suffix("gpt-6.1-sol:ultrafast", 300_000), Some(":ctx>272k"));
        assert_eq!(context_tier_suffix("gpt-6.3-astra", 272_000), None);
        assert_eq!(context_tier_suffix("gpt-6.3-astra", 272_001), Some(":ctx>272k"));
        assert_eq!(
            context_tier_suffix("global.openai.gpt-6.3-astra:fast", 300_000),
            Some(":ctx>272k")
        );
        assert_eq!(
            context_tier_suffix("gpt-6.3-astra-healthcare", 300_000),
            Some(":ctx>272k")
        );
    }

    #[test]
    fn test_claude_gemini_grok_qwen_minimax_tiers() {
        assert_eq!(context_tier_suffix("claude-haiku-5-5-20260901", 100_000), None);
        assert_eq!(
            context_tier_suffix("us.anthropic.claude-haiku-5-5-20260901-v1:0", 100_001),
            Some(":ctx>100k")
        );
        assert_eq!(context_tier_suffix("claude-opus-4-6", 500_000), None);

        assert_eq!(context_tier_suffix("gemini-3.1-pro-preview", 200_000), None);
        assert_eq!(
            context_tier_suffix("google/gemini-3.1-pro-preview", 200_001),
            Some(":ctx>200k")
        );
        assert_eq!(context_tier_suffix("gemini-2.5-pro", 250_000), Some(":ctx>200k"));
        assert_eq!(context_tier_suffix("gemini-1.5-pro", 128_001), Some(":ctx>128k"));

        assert_eq!(context_tier_suffix("grok-4.5", 199_999), None);
        assert_eq!(context_tier_suffix("grok-4.5", 200_000), Some(":ctx>200k"));

        assert_eq!(context_tier_suffix("qwen3.6-plus", 256_001), Some(":ctx>256k"));
        assert_eq!(context_tier_suffix("qwen3.7-flash", 32_000), None);
        assert_eq!(context_tier_suffix("qwen3.7-flash", 50_000), Some(":ctx>32k"));
        assert_eq!(context_tier_suffix("qwen3.7-flash", 300_000), Some(":ctx>256k"));

        assert_eq!(context_tier_suffix("minimax-m3", 512_001), Some(":ctx>512k"));
        assert_eq!(context_tier_suffix("minimax-m3.1-flash", 600_000), None);
        assert_eq!(context_tier_suffix("minimax-m4", 800_000), None);
    }

    #[test]
    fn test_strip_collector_param_tags() {
        assert_eq!(strip_collector_param_tags("gpt-5.4:fast:ctx>272k"), "gpt-5.4");
        assert_eq!(strip_collector_param_tags("gpt-5.4:ctx>272k:fast"), "gpt-5.4");
        assert_eq!(strip_collector_param_tags("gpt-5.4"), "gpt-5.4");
    }
}
