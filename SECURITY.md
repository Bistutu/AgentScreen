# Security Policy

## Scope & Honest Threat Model

AgentScreen isolates **display surfaces** for automated QA and AI agents. **It is NOT a security sandbox.** Processes placed on a virtual display run under the same OS account and share filesystem, environment variables, SSH keys, Keychain, and clipboard access.

Do not run untrusted code solely behind a virtual display — use containers or VMs for security isolation.

## Built-In Security Controls

- **No shared `/tmp` control dirs**: macOS defaults to the per-user Darwin temporary directory; Linux prefers `$XDG_RUNTIME_DIR` (`0700`).
- **Private X11 auth & SHM**: Linux sessions generate CSPRNG `MIT-MAGIC-COOKIE-1` (`0600`), bind `-nolisten tcp`, allocate SysV `MIT-SHM` strictly with `0600` (never `0777`), and immediately call `IPC_RMID` after attach.
- **Symlink-safe artifact writes**: PNG captures and `agentscreen-manifest.json` use atomic temp-file + `rename` writes and reject paths/symlinks escaping the evidence directory.
- **Explicit HITL input boundary**: `agentscreen_request_input_lease` never silently escalates to real host mouse/keyboard input.
- **Transparent identity**: Apache-2.0 source; macOS public releases require Developer ID signing and Apple notarization.

## Reporting a Vulnerability

Please report security vulnerabilities privately via GitHub Security Advisories at:
https://github.com/Bistutu/AgentScreen/security/advisories/new

Include reproduction steps, affected OS/architecture, AgentScreen version (`agentscreen --version`), and expected vs actual behavior. Please do not open public issues for unpatched security vulnerabilities.
