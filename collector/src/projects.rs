//! Groups working directory paths into canonical project roots.
//!
//! Inspired by Splitrail's `projects.rs`: one Git repository can appear under many
//! paths — subdirectories, linked worktrees (`.worktrees/`, `.worktree/`,
//! `.claude/worktrees/`, `.git/worktrees/`, sibling `<repo>-worktrees/`, or anywhere
//! else via `.git` `gitdir:` -> `commondir`). Resolving each path to its canonical
//! repository root ensures consistent project naming and hashing across worktrees
//! and subdirectories while never letting `$HOME/.git` claim unrelated projects.

use std::collections::{HashMap, HashSet};
use std::fs;
use std::path::{Component, Path, PathBuf};

/// Single-component folders inside a repository that hold linked worktrees.
const IN_REPO_WORKTREE_DIRS: [&str; 2] = [".worktrees", ".worktree"];

/// Two-component folders inside a repository that hold linked worktrees.
const IN_REPO_NESTED_WORKTREE_DIRS: [(&str, &str); 2] =
    [(".claude", "worktrees"), (".git", "worktrees")];

/// Separator used by tokscale-core when formatting worktree workspace labels.
const TOKSCALE_WORKTREE_SEP: &str = " ⑃ ";

/// Encoded worktree markers in Claude Code dash-encoded project slugs.
const ENCODED_WORKTREE_MARKERS: [&str; 2] = ["--claude-worktrees-", "--git-worktrees-"];

#[derive(Default)]
pub struct ProjectResolver {
    by_path: HashMap<String, String>,
}

impl ProjectResolver {
    /// Builds a resolver over all recorded `workspace_key` paths in the current scan.
    pub fn from_paths<'a>(
        paths: impl IntoIterator<Item = &'a str>,
        home: Option<&Path>,
    ) -> Self {
        let mut counts: HashMap<String, u64> = HashMap::new();
        for raw in paths {
            if let Some(norm) = clean_path_str(raw) {
                *counts.entry(norm).or_default() += 1;
            }
        }
        if counts.is_empty() {
            return Self::default();
        }

        let known: HashSet<String> = counts.keys().cloned().collect();
        let mut sets = UnionFind::default();
        let mut weight: HashMap<usize, u64> = HashMap::new();
        let mut is_anchor: HashSet<usize> = HashSet::new();

        for (path, &count) in &counts {
            let path_node = sets.node(path);
            let anchor = match repository_root(Path::new(path), home, &known) {
                Some(root) => {
                    let root_str = clean_path_buf(&root);
                    let root_node = sets.node(&root_str);
                    sets.union(path_node, root_node);
                    is_anchor.insert(root_node);
                    root_node
                }
                None => path_node,
            };
            *weight.entry(anchor).or_default() += count;
        }

        let groups: Vec<usize> = (0..sets.nodes.len()).map(|n| sets.find(n)).collect();
        // Best representative per connected component:
        // (is_anchor, exists_on_disk, total_weight, shorter_path_preference)
        let mut best: HashMap<usize, (bool, bool, u64, usize, String)> = HashMap::new();
        for (node, &group) in groups.iter().enumerate() {
            let path = &sets.nodes[node];
            let candidate = (
                is_anchor.contains(&node),
                is_abs_path(path) && Path::new(path).exists(),
                weight.get(&node).copied().unwrap_or(0),
                path.len(),
                path.clone(),
            );
            let entry = best.entry(group).or_insert_with(|| candidate.clone());
            let cand_rank = (candidate.0, candidate.1, candidate.2);
            let curr_rank = (entry.0, entry.1, entry.2);
            if cand_rank > curr_rank
                || (cand_rank == curr_rank
                    && (candidate.3 < entry.3
                        || (candidate.3 == entry.3 && candidate.4 < entry.4)))
            {
                *entry = candidate;
            }
        }

        let mut by_path = HashMap::with_capacity(sets.nodes.len());
        for (node, &group) in groups.iter().enumerate() {
            if let Some(winner) = best.get(&group) {
                by_path.insert(sets.nodes[node].clone(), winner.4.clone());
            }
        }

        Self { by_path }
    }

    /// Resolves a message's `(workspace_key, workspace_label)` into a canonical project string
    /// (usually the repository root path, or cleaned label fallback when no path was recorded).
    pub fn resolve<'a>(
        &'a self,
        workspace_key: Option<&'a str>,
        workspace_label: Option<&'a str>,
    ) -> Option<String> {
        if let Some(key) = workspace_key.and_then(clean_path_str) {
            if let Some(resolved) = self.by_path.get(&key) {
                return Some(resolved.clone());
            }
            if let Some(stripped) = strip_encoded_worktree(&key) {
                return Some(stripped);
            }
            return Some(key);
        }

        workspace_label
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(strip_worktree_label_suffix)
            .filter(|s| !s.is_empty())
    }
}

/// Strips tokscale-core's `"repo ⑃ worktree"` label suffix when falling back to `workspace_label`.
pub fn strip_worktree_label_suffix(label: &str) -> String {
    let trimmed = label.trim();
    if let Some((repo, _)) = trimmed.split_once(TOKSCALE_WORKTREE_SEP) {
        let r = repo.trim();
        if !r.is_empty() {
            return r.to_string();
        }
    }
    trimmed.to_string()
}

fn strip_encoded_worktree(key: &str) -> Option<String> {
    if key.contains('/') || key.contains('\\') {
        return None;
    }
    let idx = ENCODED_WORKTREE_MARKERS
        .iter()
        .filter_map(|marker| key.find(marker))
        .min()?;
    let prefix = key[..idx].trim();
    if prefix.is_empty() {
        None
    } else {
        Some(prefix.to_string())
    }
}

fn clean_path_str(raw: &str) -> Option<String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return None;
    }
    let mut s = if cfg!(windows) || is_windows_path(trimmed) {
        trimmed.replace('/', "\\")
    } else {
        trimmed.to_string()
    };
    while s.len() > 1 && (s.ends_with('/') || s.ends_with('\\')) {
        // Preserve Windows drive root like `C:\` (or `C:/`).
        if s.len() == 3 && s.as_bytes()[1] == b':' {
            break;
        }
        // Preserve UNC prefix `\\`.
        if s == "\\\\" {
            break;
        }
        s.pop();
    }
    if s.is_empty() {
        None
    } else {
        Some(s)
    }
}

fn clean_path_buf(path: &Path) -> String {
    let raw = path.to_string_lossy();
    clean_path_str(&raw).unwrap_or_else(|| raw.into_owned())
}

fn is_windows_path(s: &str) -> bool {
    let bytes = s.as_bytes();
    s.starts_with("\\\\")
        || (bytes.len() >= 3
            && bytes[0].is_ascii_alphabetic()
            && bytes[1] == b':'
            && (bytes[2] == b'/' || bytes[2] == b'\\'))
}

fn is_abs_path(s: &str) -> bool {
    s.starts_with('/') || is_windows_path(s)
}

/// Resolves the repository root for a recorded path using in-repo worktree markers,
/// filesystem `.git` inspection (stopping strictly below `$HOME`), and sibling
/// `<repo>-worktrees/` conventions.
pub fn repository_root(
    path: &Path,
    home: Option<&Path>,
    known: &HashSet<String>,
) -> Option<PathBuf> {
    let path_str = path.to_string_lossy();
    if !is_abs_path(&path_str) {
        return None;
    }

    // 1. In-repo worktree folders stay attributable even after the worktree is removed:
    //    `<repo>/.worktrees/<name>`, `<repo>/.worktree/<name>`,
    //    `<repo>/.claude/worktrees/<name>`, `<repo>/.git/worktrees/<name>`.
    let components: Vec<Component> = path.components().collect();
    for (index, component) in components.iter().enumerate() {
        if index == 0 {
            continue;
        }
        let Component::Normal(name) = component else {
            continue;
        };
        let Some(name_str) = name.to_str() else {
            continue;
        };
        if IN_REPO_WORKTREE_DIRS.contains(&name_str) {
            return Some(components[..index].iter().collect());
        }
        if let Some(Component::Normal(next)) = components.get(index + 1) {
            if let Some(next_str) = next.to_str() {
                if IN_REPO_NESTED_WORKTREE_DIRS
                    .iter()
                    .any(|&(a, b)| a == name_str && b == next_str)
                {
                    return Some(components[..index].iter().collect());
                }
            }
        }
    }

    // 2. Nearest enclosing Git checkout on disk; linked worktrees have a `.git` file
    //    pointing to `<common>/worktrees/<name>`. Stop strictly below `$HOME` so a
    //    dotfiles repository at `$HOME/.git` never claims every project.
    for dir in path
        .ancestors()
        .take_while(|dir| Some(*dir) != home && dir.parent().is_some())
    {
        let dot_git = dir.join(".git");
        if dot_git.is_dir() {
            return Some(dir.to_path_buf());
        }
        if dot_git.is_file() {
            return Some(main_worktree(&dot_git).unwrap_or_else(|| dir.to_path_buf()));
        }
    }

    // 3. Removed worktree from a sibling `<repo>-worktrees/` folder whose main checkout
    //    sits inside that folder (`<repo>-worktrees/<repo>`) or next to it (`<repo>`).
    path.ancestors().skip(1).find_map(|dir| {
        let repo = dir
            .file_name()?
            .to_str()?
            .strip_suffix("-worktrees")
            .filter(|repo| !repo.is_empty())?;
        [dir.join(repo), dir.with_file_name(repo)]
            .into_iter()
            .filter(|checkout| checkout != path)
            .find(|checkout| {
                checkout.join(".git").exists()
                    || known.contains(&clean_path_buf(checkout))
            })
    })
}

/// Resolves the main working tree of a linked Git worktree from its `.git` file
/// (`gitdir: <common dir>/worktrees/<name>`) and `<gitdir>/commondir`.
/// Git submodules have no `commondir` and therefore remain independent projects.
fn main_worktree(dot_git: &Path) -> Option<PathBuf> {
    let link = fs::read_to_string(dot_git).ok()?;
    let gitdir_raw = link.trim().strip_prefix("gitdir:")?.trim();
    if gitdir_raw.is_empty() {
        return None;
    }
    let gitdir = dot_git.parent()?.join(gitdir_raw);
    let common_raw = fs::read_to_string(gitdir.join("commondir")).ok()?;
    let common = normalize_lexical(&gitdir.join(common_raw.trim()));
    if common.file_name().and_then(|s| s.to_str()) == Some(".git") {
        common.parent().map(Path::to_path_buf)
    } else {
        Some(common)
    }
}

fn normalize_lexical(path: &Path) -> PathBuf {
    let mut normalized = PathBuf::new();
    for component in path.components() {
        match component {
            Component::CurDir => {}
            Component::ParentDir => {
                normalized.pop();
            }
            other => normalized.push(other),
        }
    }
    normalized
}

#[derive(Default)]
struct UnionFind {
    nodes: Vec<String>,
    index: HashMap<String, usize>,
    parent: Vec<usize>,
}

impl UnionFind {
    fn node(&mut self, value: &str) -> usize {
        if let Some(&idx) = self.index.get(value) {
            return idx;
        }
        let idx = self.nodes.len();
        self.nodes.push(value.to_string());
        self.index.insert(value.to_string(), idx);
        self.parent.push(idx);
        idx
    }

    fn find(&mut self, mut node: usize) -> usize {
        while self.parent[node] != node {
            self.parent[node] = self.parent[self.parent[node]];
            node = self.parent[node];
        }
        node
    }

    fn union(&mut self, left: usize, right: usize) {
        let (l, r) = (self.find(left), self.find(right));
        if l != r {
            self.parent[r] = l;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::{SystemTime, UNIX_EPOCH};

    fn unique_tmp_dir(tag: &str) -> PathBuf {
        let ns = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let dir = std::env::temp_dir().join(format!(
            "yukideck-proj-test-{tag}-{}-{ns}",
            std::process::id()
        ));
        fs::create_dir_all(&dir).unwrap();
        dir
    }

    fn link_worktree(common_dir: &Path, worktree: &Path) {
        let gitdir = common_dir.join("worktrees").join("linked");
        fs::create_dir_all(&gitdir).unwrap();
        fs::write(gitdir.join("commondir"), "../..\n").unwrap();
        fs::create_dir_all(worktree).unwrap();
        fs::write(
            worktree.join(".git"),
            format!("gitdir: {}\n", gitdir.display()),
        )
        .unwrap();
    }

    #[test]
    fn merges_subdirs_linked_worktrees_and_in_repo_worktree_markers() {
        let home = unique_tmp_dir("merges");
        let main = home.join("code").join("yukideck");
        let subdir = main.join("backend").join("internal");
        fs::create_dir_all(main.join(".git")).unwrap();
        fs::create_dir_all(&subdir).unwrap();

        let ext_wt = home.join("elsewhere").join("yukideck-feat");
        link_worktree(&main.join(".git"), &ext_wt);
        let ext_wt_sub = ext_wt.join("frontend");
        fs::create_dir_all(&ext_wt_sub).unwrap();

        // Deleted worktrees under `.worktrees/` and `.claude/worktrees/`
        let deleted_wt_1 = main.join(".worktrees").join("old-branch").join("src");
        let deleted_wt_2 = main.join(".claude").join("worktrees").join("task-42");

        // Submodule has `.git` file WITHOUT `commondir` -> stays independent
        let submod_gitdir = main.join(".git").join("modules").join("submod");
        fs::create_dir_all(&submod_gitdir).unwrap();
        let submod = main.join("submod");
        fs::create_dir_all(&submod).unwrap();
        fs::write(
            submod.join(".git"),
            format!("gitdir: {}\n", submod_gitdir.display()),
        )
        .unwrap();

        let main_s = clean_path_buf(&main);
        let sub_s = clean_path_buf(&subdir);
        let wt_s = clean_path_buf(&ext_wt);
        let wt_sub_s = clean_path_buf(&ext_wt_sub);
        let del1_s = clean_path_buf(&deleted_wt_1);
        let del2_s = clean_path_buf(&deleted_wt_2);
        let submod_s = clean_path_buf(&submod);

        let resolver = ProjectResolver::from_paths(
            [
                main_s.as_str(),
                sub_s.as_str(),
                wt_s.as_str(),
                wt_sub_s.as_str(),
                del1_s.as_str(),
                del2_s.as_str(),
                submod_s.as_str(),
            ],
            Some(&home),
        );

        for p in [&main_s, &sub_s, &wt_s, &wt_sub_s, &del1_s, &del2_s] {
            assert_eq!(
                resolver.resolve(Some(p), None).as_deref(),
                Some(main_s.as_str()),
                "expected {p} to resolve to {main_s}"
            );
        }
        assert_eq!(
            resolver.resolve(Some(&submod_s), None).as_deref(),
            Some(submod_s.as_str()),
            "submodule without commondir must remain its own project"
        );

        let _ = fs::remove_dir_all(&home);
    }

    #[test]
    fn merges_sibling_worktrees_folder_and_respects_home_boundary() {
        let home = unique_tmp_dir("home-boundary");
        // Dotfiles repo at $HOME/.git must NOT claim projects inside $HOME.
        fs::create_dir_all(home.join(".git")).unwrap();
        let notes = home.join("notes");
        fs::create_dir_all(&notes).unwrap();

        // Sibling `<repo>-worktrees/` convention
        let wt_folder = home.join("src").join("demo-worktrees");
        let main_checkout = wt_folder.join("demo");
        fs::create_dir_all(main_checkout.join(".git")).unwrap();
        let removed_wt = wt_folder.join("demo-issue-9");

        // Bare repo with linked worktree
        let bare = home.join("src").join("tool.git");
        let bare_wt = home.join("src").join("tool-main");
        link_worktree(&bare, &bare_wt);

        let notes_s = clean_path_buf(&notes);
        let main_s = clean_path_buf(&main_checkout);
        let rem_s = clean_path_buf(&removed_wt);
        let bare_s = clean_path_buf(&bare);
        let bare_wt_s = clean_path_buf(&bare_wt);

        let resolver = ProjectResolver::from_paths(
            [
                notes_s.as_str(),
                main_s.as_str(),
                rem_s.as_str(),
                bare_wt_s.as_str(),
            ],
            Some(&home),
        );

        assert_eq!(
            resolver.resolve(Some(&notes_s), None).as_deref(),
            Some(notes_s.as_str())
        );
        assert_eq!(
            resolver.resolve(Some(&rem_s), None).as_deref(),
            Some(main_s.as_str())
        );
        assert_eq!(
            resolver.resolve(Some(&bare_wt_s), None).as_deref(),
            Some(bare_s.as_str())
        );

        let _ = fs::remove_dir_all(&home);
    }

    #[test]
    fn strips_tokscale_worktree_label_fallback() {
        let resolver = ProjectResolver::default();
        assert_eq!(
            resolver.resolve(None, Some("yukideck ⑃ feat-context")).as_deref(),
            Some("yukideck")
        );
        assert_eq!(
            resolver.resolve(Some("-home-ling-code-yukideck--claude-worktrees-t1"), None).as_deref(),
            Some("-home-ling-code-yukideck")
        );
    }

    #[test]
    fn normalizes_windows_separators() {
        assert_eq!(
            clean_path_str("C:/Users/runner/code/yukideck/").as_deref(),
            Some(r"C:\Users\runner\code\yukideck")
        );
        assert_eq!(
            clean_path_str(r"C:\Users\runner\code/yukideck\").as_deref(),
            Some(r"C:\Users\runner\code\yukideck")
        );
        assert_eq!(clean_path_str("C:/").as_deref(), Some(r"C:\"));
        assert_eq!(
            clean_path_str(r"\\server\share/repo/").as_deref(),
            Some(r"\\server\share\repo")
        );

        let slash = "C:/Users/runner/code/yukideck";
        let mixed = r"C:\Users\runner\code/yukideck";
        let native = r"C:\Users\runner\code\yukideck";
        let resolver = ProjectResolver::from_paths([slash, mixed, native], None);
        for p in [slash, mixed, native] {
            assert_eq!(resolver.resolve(Some(p), None).as_deref(), Some(native));
        }
    }
}
