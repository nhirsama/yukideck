use std::env;
use std::path::Path;
use std::process::Command;

fn main() {
    println!("cargo:rerun-if-env-changed=YUKIDECK_PROBE_VERSION");

    // Re-run when git HEAD or refs change so local builds always embed the current tag/commit.
    if Path::new("../.git/HEAD").exists() {
        println!("cargo:rerun-if-changed=../.git/HEAD");
    }
    if Path::new("../.git/refs").exists() {
        println!("cargo:rerun-if-changed=../.git/refs");
    }
    if Path::new("../.git/packed-refs").exists() {
        println!("cargo:rerun-if-changed=../.git/packed-refs");
    }

    let version = env::var("YUKIDECK_PROBE_VERSION")
        .ok()
        .map(|s| s.trim().trim_start_matches('v').to_string())
        .filter(|s| !s.is_empty())
        .or_else(detect_git_version)
        .unwrap_or_else(|| "dev".to_string());

    println!("cargo:rustc-env=PROBE_BUILD_VERSION={version}");
}

fn detect_git_version() -> Option<String> {
    // 1. Exact release tag on HEAD (e.g. "v0.1.18" -> "0.1.18")
    if let Some(tag) = run_git(&["describe", "--tags", "--exact-match", "HEAD"]) {
        let clean = tag.trim_start_matches('v');
        if !clean.is_empty() {
            return Some(clean.to_string());
        }
    }

    // 2. Nearest ancestor tag + short commit hash (e.g. "0.1.17+413fccd")
    let sha = run_git(&["rev-parse", "--short=7", "HEAD"])?;
    if let Some(tag) = run_git(&["describe", "--tags", "--abbrev=0", "HEAD"]) {
        let clean = tag.trim_start_matches('v');
        if !clean.is_empty() {
            return Some(format!("{clean}+{sha}"));
        }
    }

    Some(format!("dev-{sha}"))
}

fn run_git(args: &[&str]) -> Option<String> {
    let out = Command::new("git").args(args).output().ok()?;
    if !out.status.success() {
        return None;
    }
    let s = String::from_utf8(out.stdout).ok()?;
    let trimmed = s.trim();
    if trimmed.is_empty() {
        None
    } else {
        Some(trimmed.to_string())
    }
}
