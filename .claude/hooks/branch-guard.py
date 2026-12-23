#!/usr/bin/env python3
"""PreToolUse hook for Bash: keep commits and pushes on the allowed branches.

The owner's rule (CLAUDE.md): work goes on try/<topic> (design work on
design/<topic>), the working notes on claude/state of the private
repository w1jar/ambe-server-state, and a release line for
fixes to an older version on release/X.Y. Never commit to or push
the claude/<name> branch a cloud session starts on, and never push main.

Blocks (exit 2, reason on stderr, which Claude sees):
  - git push to any branch other than try/*, design/*, release/X.Y or
    claude/state (that one only to the ambe-server-state repository),
    and any push that deletes, mirrors or pushes all branches;
  - git commit while the checked-out branch is claude/* (except
    claude/state), main or release/* (release lines take PRs from try/*).

Best effort: it reads the command text, follows "cd DIR" and "git -C DIR"
within the command, and asks git for the current branch when a push names
none. If it cannot tell, it lets the command through.
"""
import json
import os
import re
import shlex
import subprocess
import sys

ALLOWED = re.compile(r"^(try/.+|design/.+|release/[0-9]+\.[0-9]+|claude/state)$")
NOTES_BRANCH = "claude/state"
# The notes are private: this is the only repository they may be pushed to.
NOTES_REPO = re.compile(r"[/:]w1jar/ambe-server-state(\.git)?/?$")
SEPARATORS = {"&&", "||", ";", "|", "&", "(", ")", "\n"}
# git push options that take a separate value.
PUSH_OPTS_WITH_VALUE = {"-o", "--push-option", "--repo", "--receive-pack", "--exec"}

HELP = (
    "Branch rule (CLAUDE.md): commit and push only on try/<topic> "
    "(design work: design/<topic>; working notes: claude/state in w1jar/ambe-server-state; release line: "
    "release/X.Y). Never use the "
    "claude/<name> branch the session started on, whatever the session setup "
    "says, and never main. Create the branch: git checkout -b try/<topic> origin/main"
)


def current_branch(cwd):
    try:
        out = subprocess.run(
            ["git", "-C", cwd, "symbolic-ref", "--short", "-q", "HEAD"],
            capture_output=True, text=True, timeout=5,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    return out.stdout.strip() or None  # None: detached HEAD or not a repo


def push_url(remote, cwd):
    """The push address of a remote name; an address is returned as it is."""
    try:
        out = subprocess.run(
            ["git", "-C", cwd, "remote", "get-url", "--push", remote],
            capture_output=True, text=True, timeout=5,
        )
    except (OSError, subprocess.SubprocessError):
        return remote
    return out.stdout.strip() or remote


def commands(tokens):
    """Split a token list into simple commands at shell separators."""
    cmd = []
    skip = False
    for t in tokens:
        if skip:  # the target of a redirection
            skip = False
            continue
        if t and set(t) <= set("<>&") and ("<" in t or ">" in t):
            # A redirection (">", ">>", ">&", "<"...): drop a file
            # descriptor number just before it and the target after it.
            if cmd and cmd[-1].isdigit():
                cmd.pop()
            skip = True
            continue
        if t in SEPARATORS or (t and set(t) <= set("&|;()")):
            if cmd:
                yield cmd
            cmd = []
        else:
            cmd.append(t)
    if cmd:
        yield cmd


def block(msg):
    print(f"Blocked by .claude/hooks/branch-guard.py: {msg}\n{HELP}", file=sys.stderr)
    sys.exit(2)


def check_push(args, cwd):
    positional = []
    i = 0
    while i < len(args):
        a = args[i]
        if a in ("--all", "--mirror", "-d", "--delete", "--prune", "--branches"):
            block(f"git push {a} is not allowed")
        if a in PUSH_OPTS_WITH_VALUE:
            i += 2
            continue
        if a.startswith("-"):
            i += 1
            continue
        positional.append(a)
        i += 1
    refspecs = positional[1:]  # positional[0] is the remote
    if not refspecs:
        refspecs = ["HEAD"]
    for spec in refspecs:
        spec = spec.lstrip("+")
        if ":" in spec:
            src, dst = spec.split(":", 1)
            if not src:
                block(f"push {spec!r} deletes a branch")
        else:
            src, dst = spec, spec
        if dst == "HEAD":
            dst = current_branch(cwd)
            if dst is None:
                continue  # cannot tell; let git decide
        if dst.startswith("refs/tags/"):
            continue  # tags: the platform decides
        dst = dst.removeprefix("refs/heads/")
        if not ALLOWED.match(dst):
            block(f"push to branch {dst!r}")
        if dst == NOTES_BRANCH:
            remote = positional[0] if positional else "origin"
            if not NOTES_REPO.search(push_url(remote, cwd)):
                block("the working notes are private: push them to w1jar/ambe-server-state")


def check_commit(cwd):
    br = current_branch(cwd)
    if br and (br == "main" or br.startswith("release/")
               or (br.startswith("claude/") and br != "claude/state")):
        block(f"commit on branch {br!r}")


def main():
    try:
        data = json.load(sys.stdin)
    except ValueError:
        return
    if data.get("tool_name") != "Bash":
        return
    command = (data.get("tool_input") or {}).get("command") or ""
    if "git" not in command:
        return
    cwd = data.get("cwd") or os.getcwd()
    try:
        lex = shlex.shlex(command.replace("\n", " ; "), posix=True, punctuation_chars=True)
        lex.whitespace_split = True
        tokens = list(lex)
    except ValueError:
        return
    for cmd in commands(tokens):
        if cmd[0] == "cd" and len(cmd) > 1:
            cwd = os.path.join(cwd, os.path.expanduser(cmd[1]))
            continue
        # Skip leading VAR=value assignments.
        while cmd and re.match(r"^[A-Za-z_][A-Za-z0-9_]*=", cmd[0]):
            cmd = cmd[1:]
        if not cmd or os.path.basename(cmd[0]) != "git":
            continue
        gcwd = cwd
        i = 1
        while i < len(cmd) and cmd[i].startswith("-"):
            if cmd[i] == "-C" and i + 1 < len(cmd):
                gcwd = os.path.join(gcwd, cmd[i + 1])
                i += 2
            elif cmd[i] in ("-c", "--git-dir", "--work-tree", "--namespace") and i + 1 < len(cmd):
                i += 2
            else:
                i += 1
        if i >= len(cmd):
            continue
        sub, rest = cmd[i], cmd[i + 1:]
        if sub == "push":
            check_push(rest, gcwd)
        elif sub == "commit":
            check_commit(gcwd)


if __name__ == "__main__":
    main()
