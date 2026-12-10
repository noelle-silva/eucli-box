#![allow(dead_code)] // Ported-from-reference interfaces, some not yet wired into the protocol; kept for later stages.
//! Post-argv semantic checks ported from Claude Code `utils/bash/ast.ts`
//! (checkSemantics). Runs after parsing to catch commands that tokenize fine
//! but are dangerous by name or argument content. Returns the first failure.

use once_cell::sync::Lazy;
use regex::Regex;

use crate::protocol::InternalCommand;

fn eval_like_builtins() -> &'static [&'static str] {
    &[
        "eval", "source", ".", "exec", "command", "builtin", "fc", "coproc", "noglob",
        "nocorrect", "trap", "enable", "mapfile", "readarray", "hash", "bind", "complete",
        "compgen", "alias", "let",
    ]
}

fn zsh_dangerous_builtins() -> &'static [&'static str] {
    &[
        "zmodload", "emulate", "sysopen", "sysread", "syswrite", "sysseek", "zpty", "ztcp",
        "zsocket", "zf_rm", "zf_mv", "zf_ln", "zf_chmod", "zf_chown", "zf_mkdir", "zf_rmdir",
        "zf_chgrp",
    ]
}

fn shell_keywords() -> &'static [&'static str] {
    // Exact set from Claude Code bashParser.ts SHELL_KEYWORDS.
    &[
        "if", "then", "elif", "else", "fi", "while", "until", "for", "in", "do", "done", "case",
        "esac", "function", "select",
    ]
}

static SUBSCRIPT_EVAL_FLAGS: Lazy<std::collections::HashMap<&'static str, &'static [&'static str]>> =
    Lazy::new(|| {
        let mut m = std::collections::HashMap::new();
        m.insert("test", &["-v", "-R"][..]);
        m.insert("[", &["-v", "-R"][..]);
        m.insert("[[", &["-v", "-R"][..]);
        m.insert("printf", &["-v"][..]);
        m.insert("read", &["-a"][..]);
        m.insert("unset", &["-v"][..]);
        m.insert("wait", &["-p"][..]);
        m
    });

const TEST_ARITH_CMP_OPS: &[&str] = &["-eq", "-ne", "-lt", "-le", "-gt", "-ge"];
const BARE_SUBSCRIPT_NAME_BUILTINS: &[&str] = &["read", "unset"];
const READ_DATA_FLAGS: &[&str] = &["-p", "-d", "-n", "-N", "-t", "-u", "-i"];

static PROC_ENVIRON_RE: Lazy<Regex> = Lazy::new(|| Regex::new(r"/proc/.*/environ").unwrap());
static NEWLINE_HASH_RE: Lazy<Regex> = Lazy::new(|| Regex::new(r"\n[ \t]*#").unwrap());
static DURATION_RE: Lazy<Regex> =
    Lazy::new(|| Regex::new(r"^\d+(?:\.\d+)?[smhd]?$").unwrap());
static NICE_DURATION_RE: Lazy<Regex> = Lazy::new(|| Regex::new(r"^-?\d+$").unwrap());
static VALUE_RE: Lazy<Regex> = Lazy::new(|| Regex::new(r"^[A-Za-z0-9_.+-]+$").unwrap());
static TIMEOUT_KILL_AFTER_RE: Lazy<Regex> =
    Lazy::new(|| Regex::new(r"^--(?:kill-after|signal)=[A-Za-z0-9_.+-]+$").unwrap());
static TIMEOUT_SHORT_FLAG_RE: Lazy<Regex> =
    Lazy::new(|| Regex::new(r"^-[ks][A-Za-z0-9_.+-]+$").unwrap());
static STDBUF_SHORT_FLAG_RE: Lazy<Regex> = Lazy::new(|| Regex::new(r"^-[ioe]$").unwrap());
static STDBUF_FUSED_FLAG_RE: Lazy<Regex> = Lazy::new(|| Regex::new(r"^-[ioe].").unwrap());
static STDBUF_LONG_FLAG_RE: Lazy<Regex> =
    Lazy::new(|| Regex::new(r"^--(input|output|error)=").unwrap());
static JQ_SYSTEM_RE: Lazy<Regex> = Lazy::new(|| Regex::new(r"\bsystem\s*\(").unwrap());

/// Claude-style post-argv verdict split:
/// - `Dangerous`  - the command is provably dangerous by name/content
///   (eval-like builtins, subscript injection, procfs access,
///   jq system(), newline-hash hiding).
/// - `Untrusted`  - argv cannot be fully trusted (fail-closed per Claude),
///   the caller must ask instead of auto-approving.
#[derive(Debug, PartialEq, Eq)]
pub enum SemanticVerdict {
    Safe,
    Dangerous(String),
    Untrusted(String),
}

impl SemanticVerdict {
    pub fn dangerous_msg(&self) -> Option<&str> {
        match self {
            SemanticVerdict::Dangerous(m) => Some(m),
            _ => None,
        }
    }
}

pub fn check_semantics(commands: &[InternalCommand]) -> SemanticVerdict {
    commands
        .iter()
        .find_map(check_command_semantics)
        .unwrap_or(SemanticVerdict::Safe)
}

/// Run the post-argv semantic checks for one command in their defined order.
/// `None` means the command passed every check.
fn check_command_semantics(cmd: &InternalCommand) -> Option<SemanticVerdict> {
    let argv = match strip_safe_wrappers(&cmd.argv) {
        Ok(argv) => argv,
        Err(verdict) => return Some(verdict),
    };
    let name = argv.first()?;
    check_command_name(name)
        .or_else(|| check_subscript_eval(name, &argv))
        .or_else(|| check_double_bracket_arith(name, &argv))
        .or_else(|| check_bare_subscript_names(name, &argv))
        .or_else(|| check_shell_keyword(name))
        .or_else(|| check_newline_hash(cmd))
        .or_else(|| check_jq(name, &argv))
        .or_else(|| check_dangerous_builtins(name, &argv))
        .or_else(|| check_proc_environ(cmd))
}

/// Strip safe wrapper commands (time, nohup, timeout N, nice -n N, env
/// VAR=..., stdbuf) so the wrapped command is the one checked.
fn strip_safe_wrappers(argv: &[String]) -> Result<Vec<String>, SemanticVerdict> {
    let mut remaining = argv.to_vec();
    loop {
        match strip_one_wrapper(&remaining) {
            Ok(Some(stripped)) => remaining = stripped,
            Ok(None) => return Ok(remaining),
            Err(verdict) => return Err(verdict),
        }
    }
}

/// Strip one leading wrapper. `Ok(None)` means no further wrapper can be
/// stripped and the command name is now at the front.
fn strip_one_wrapper(argv: &[String]) -> Result<Option<Vec<String>>, SemanticVerdict> {
    match argv.first().map(String::as_str) {
        Some("time") | Some("nohup") => Ok(Some(argv[1..].to_vec())),
        Some("timeout") => strip_timeout_wrapper(argv),
        Some("nice") => strip_nice_wrapper(argv),
        Some("env") => strip_env_wrapper(argv),
        Some("stdbuf") => strip_stdbuf_wrapper(argv),
        _ => Ok(None),
    }
}

/// `timeout [flags] DURATION command...`; unknown flags or durations leave
/// the wrapped command statically unknowable.
fn strip_timeout_wrapper(argv: &[String]) -> Result<Option<Vec<String>>, SemanticVerdict> {
    let mut i = 1;
    let mut failed = false;
    while i < argv.len() {
        let arg = argv[i].clone();
        if matches!(arg.as_str(), "--foreground" | "--preserve-status" | "--verbose")
            || TIMEOUT_KILL_AFTER_RE.is_match(&arg)
        {
            i += 1;
        } else if (arg == "--kill-after" || arg == "--signal")
            && i + 1 < argv.len()
            && VALUE_RE.is_match(&argv[i + 1])
        {
            i += 2;
        } else if arg.starts_with("--") {
            failed = true;
            break;
        } else if arg == "-v" {
            i += 1;
        } else if (arg == "-k" || arg == "-s")
            && i + 1 < argv.len()
            && VALUE_RE.is_match(&argv[i + 1])
        {
            i += 2;
        } else if TIMEOUT_SHORT_FLAG_RE.is_match(&arg) {
            i += 1;
        } else if arg.starts_with('-') {
            failed = true;
            break;
        } else {
            break;
        }
    }
    if failed {
        return Err(SemanticVerdict::Untrusted(
            "timeout with unknown flag cannot be statically analyzed".into(),
        ));
    }
    let Some(dur) = argv.get(i) else {
        return Ok(None);
    };
    if !DURATION_RE.is_match(dur) {
        return Err(SemanticVerdict::Untrusted(format!(
            "timeout duration '{dur}' cannot be statically analyzed"
        )));
    }
    Ok(Some(argv[i + 1..].to_vec()))
}

/// `nice [-n N] command...`; expansion in the niceness argument leaves the
/// wrapped command statically unknowable.
fn strip_nice_wrapper(argv: &[String]) -> Result<Option<Vec<String>>, SemanticVerdict> {
    if argv.get(1).map(String::as_str) == Some("-n")
        && argv.get(2).map(String::as_str).is_some_and(|v| NICE_DURATION_RE.is_match(v))
    {
        Ok(Some(argv[3..].to_vec()))
    } else if argv.get(1).is_some_and(|v| NICE_DURATION_RE.is_match(v)) {
        Ok(Some(argv[2..].to_vec()))
    } else if argv
        .get(1)
        .is_some_and(|v| v.contains('$') || v.contains('(') || v.contains('`'))
    {
        Err(SemanticVerdict::Untrusted(
            "nice argument contains expansion — cannot statically determine wrapped command".into(),
        ))
    } else {
        Ok(Some(argv[1..].to_vec()))
    }
}

/// `env [flags] [VAR=value...] command...`; unknown flags leave the wrapped
/// command statically unknowable.
fn strip_env_wrapper(argv: &[String]) -> Result<Option<Vec<String>>, SemanticVerdict> {
    let mut i = 1;
    let mut failed = false;
    while i < argv.len() {
        let arg = argv[i].clone();
        if (arg.contains('=') && !arg.starts_with('-'))
            || matches!(arg.as_str(), "-i" | "-0" | "-v")
        {
            i += 1;
        } else if arg == "-u" && i + 1 < argv.len() {
            i += 2;
        } else if arg.starts_with('-') {
            failed = true;
            break;
        } else {
            break;
        }
    }
    if failed {
        let flag = argv.get(i).cloned().unwrap_or_default();
        return Err(SemanticVerdict::Untrusted(format!(
            "env with '{flag}' flag cannot be statically analyzed"
        )));
    }
    if i < argv.len() {
        Ok(Some(argv[i..].to_vec()))
    } else {
        Ok(None)
    }
}

/// `stdbuf [flags] command...`; unknown flags leave the wrapped command
/// statically unknowable.
fn strip_stdbuf_wrapper(argv: &[String]) -> Result<Option<Vec<String>>, SemanticVerdict> {
    let mut i = 1;
    let mut failed = false;
    while i < argv.len() {
        let arg = argv[i].clone();
        if STDBUF_SHORT_FLAG_RE.is_match(&arg) && i + 1 < argv.len() {
            i += 2;
        } else if STDBUF_FUSED_FLAG_RE.is_match(&arg) || STDBUF_LONG_FLAG_RE.is_match(&arg) {
            i += 1;
        } else if arg.starts_with('-') {
            failed = true;
            break;
        } else {
            break;
        }
    }
    if failed {
        return Err(SemanticVerdict::Untrusted(
            "stdbuf with unknown flag cannot be statically analyzed".into(),
        ));
    }
    if i > 1 && i < argv.len() {
        Ok(Some(argv[i..].to_vec()))
    } else {
        Ok(None)
    }
}

fn check_command_name(name: &str) -> Option<SemanticVerdict> {
    if name.is_empty() {
        return Some(SemanticVerdict::Untrusted(
            "Empty command name — argv[0] may not reflect what bash runs".into(),
        ));
    }
    if name.contains("__CMDSUB_OUTPUT__") || name.contains("__TRACKED_VAR__") {
        return Some(SemanticVerdict::Untrusted(
            "Command name is runtime-determined (placeholder argv[0])".into(),
        ));
    }
    if name.starts_with('-') || name.starts_with('|') || name.starts_with('&') {
        return Some(SemanticVerdict::Untrusted(
            "Command appears to be an incomplete fragment".into(),
        ));
    }
    None
}

/// Subscript-eval flags (test/[/[[/printf/read/unset/wait + array subscripts).
fn check_subscript_eval(name: &str, argv: &[String]) -> Option<SemanticVerdict> {
    let danger_flags = SUBSCRIPT_EVAL_FLAGS.get(name)?;
    for i in 1..argv.len() {
        let arg = argv[i].clone();
        if danger_flags.contains(&arg.as_str())
            && argv.get(i + 1).map(String::as_str).is_some_and(|v| v.contains('['))
        {
            return Some(SemanticVerdict::Dangerous(
                "'X OPERAND contains array subscript — bash evaluates $(cmd) in subscripts".into(),
            ));
        }
        if arg.len() > 2 && arg.starts_with('-') && !arg.starts_with("--") && !arg.contains('[') {
            for &flag in *danger_flags {
                if flag.len() == 2
                    && arg.contains(&flag[1..2])
                    && argv.get(i + 1).map(String::as_str).is_some_and(|v| v.contains('['))
                {
                    return Some(SemanticVerdict::Dangerous(
                        "combined flag operand contains array subscript — bash evaluates $(cmd) in subscripts"
                            .into(),
                    ));
                }
            }
        }
        for &flag in *danger_flags {
            if flag.len() == 2 && arg.starts_with(flag) && arg.len() > 2 && arg.contains('[') {
                return Some(SemanticVerdict::Dangerous(
                    "fused flag operand contains array subscript — bash evaluates $(cmd) in subscripts"
                        .into(),
                ));
            }
        }
    }
    None
}

/// `[[ ARG OP ARG ]]` arithmetic comparison.
fn check_double_bracket_arith(name: &str, argv: &[String]) -> Option<SemanticVerdict> {
    if name != "[[" {
        return None;
    }
    for i in 2..argv.len() {
        if !TEST_ARITH_CMP_OPS.contains(&argv[i].as_str()) {
            continue;
        }
        if argv.get(i - 1).is_some_and(|v| v.contains('['))
            || argv.get(i + 1).is_some_and(|v| v.contains('['))
        {
            return Some(SemanticVerdict::Dangerous(
                "[[ ... operand contains array subscript — bash arithmetically evaluates $(cmd) in subscripts"
                    .into(),
            ));
        }
    }
    None
}

/// read/unset treat every bare positional as a NAME.
fn check_bare_subscript_names(name: &str, argv: &[String]) -> Option<SemanticVerdict> {
    if !BARE_SUBSCRIPT_NAME_BUILTINS.contains(&name) {
        return None;
    }
    let mut skip_next = false;
    for arg in argv.iter().skip(1) {
        let arg = arg.clone();
        if skip_next {
            skip_next = false;
            continue;
        }
        if let Some(stripped) = arg.strip_prefix('-') {
            if name == "read" {
                if READ_DATA_FLAGS.contains(&arg.as_str()) {
                    skip_next = true;
                } else if arg.len() > 2 && !arg.starts_with("--") {
                    for (j, ch) in stripped.chars().enumerate() {
                        if READ_DATA_FLAGS.contains(&format!("-{ch}").as_str().to_owned().as_str()) {
                            if j == arg.len() - 2 {
                                skip_next = true;
                            }
                            break;
                        }
                    }
                }
            }
            continue;
        }
        if arg.contains('[') {
            return Some(SemanticVerdict::Dangerous(
                "'read'/'unset' positional NAME contains array subscript — bash evaluates $(cmd) in subscripts"
                    .into(),
            ));
        }
    }
    None
}

/// Shell reserved keywords as argv[0] indicate a tree-sitter mis-parse.
fn check_shell_keyword(name: &str) -> Option<SemanticVerdict> {
    if !shell_keywords().contains(&name) {
        return None;
    }
    Some(SemanticVerdict::Untrusted(format!(
        "Shell keyword '{name}' as command name — tree-sitter mis-parse"
    )))
}

/// Newline followed by # inside argv, env values, redirect targets.
fn check_newline_hash(cmd: &InternalCommand) -> Option<SemanticVerdict> {
    if cmd.argv.iter().any(|arg| hides_newline_hash(arg)) {
        return Some(SemanticVerdict::Untrusted(
            "Newline followed by # inside a quoted argument can hide arguments from path validation"
                .into(),
        ));
    }
    if cmd.env_vars.iter().any(|(_, value)| hides_newline_hash(value)) {
        return Some(SemanticVerdict::Untrusted(
            "Newline followed by # inside an env var value can hide arguments from path validation"
                .into(),
        ));
    }
    if cmd.redirects.iter().any(|r| hides_newline_hash(&r.target)) {
        return Some(SemanticVerdict::Untrusted(
            "Newline followed by # inside a redirect target can hide arguments from path validation"
                .into(),
        ));
    }
    None
}

fn hides_newline_hash(text: &str) -> bool {
    text.contains('\n') && NEWLINE_HASH_RE.is_match(text)
}

/// jq system() and dangerous flags.
fn check_jq(name: &str, argv: &[String]) -> Option<SemanticVerdict> {
    if name != "jq" {
        return None;
    }
    if argv.iter().any(|arg| JQ_SYSTEM_RE.is_match(arg)) {
        return Some(SemanticVerdict::Dangerous(
            "jq command contains system() function which executes arbitrary commands".into(),
        ));
    }
    if argv.iter().any(|arg| {
        Regex::new(r"^(?:-[fL](?:$|[^A-Za-z])|--(?:from-file|rawfile|slurpfile|library-path)(?:$|=))")
            .unwrap()
            .is_match(arg)
    }) {
        return Some(SemanticVerdict::Dangerous(
            "jq command contains dangerous flags that could execute code or read arbitrary files"
                .into(),
        ));
    }
    None
}

fn check_dangerous_builtins(name: &str, argv: &[String]) -> Option<SemanticVerdict> {
    if zsh_dangerous_builtins().contains(&name) {
        return Some(SemanticVerdict::Dangerous(format!(
            "Zsh builtin '{name}' can bypass security checks"
        )));
    }
    if !eval_like_builtins().contains(&name) {
        return None;
    }
    if is_readonly_eval_builtin(name, argv) {
        return None;
    }
    Some(SemanticVerdict::Dangerous(format!(
        "'{name}' evaluates arguments as shell code"
    )))
}

/// Eval-like builtins whose listing subcommands only print existing names/paths.
fn is_readonly_eval_builtin(name: &str, argv: &[String]) -> bool {
    match name {
        // command -v/-V are POSIX existence checks that only print paths.
        "command" => matches!(argv.get(1).map(String::as_str), Some("-v") | Some("-V")),
        // fc -l / -ln only list history.
        "fc" => !argv[1..]
            .iter()
            .any(|arg| Regex::new(r"^-[^-]*[es]").unwrap().is_match(arg)),
        // compgen -c/-f/-v only list completions.
        "compgen" => !argv[1..]
            .iter()
            .any(|arg| Regex::new(r"^-[^-]*[CFW]").unwrap().is_match(arg)),
        _ => false,
    }
}

/// /proc/*/environ exposes env vars of other processes.
fn check_proc_environ(cmd: &InternalCommand) -> Option<SemanticVerdict> {
    const EXPOSES_SECRETS: &str = "Accesses /proc/*/environ which may expose secrets";
    if cmd
        .argv
        .iter()
        .any(|arg| arg.contains("/proc/") && PROC_ENVIRON_RE.is_match(arg))
    {
        return Some(SemanticVerdict::Dangerous(EXPOSES_SECRETS.into()));
    }
    if cmd
        .redirects
        .iter()
        .any(|r| r.target.contains("/proc/") && PROC_ENVIRON_RE.is_match(&r.target))
    {
        return Some(SemanticVerdict::Dangerous(EXPOSES_SECRETS.into()));
    }
    None
}
