# Security Policy

Disk Space Cowboy deletes files for a living, so we take safety bugs seriously.

## Reporting a vulnerability

Please **do not** open a public issue. Use GitHub's private vulnerability
reporting: go to the repository's **Security** tab and choose
**Report a vulnerability**.

Especially interesting:

- Any way to make dscowboy change the disk without explicit human approval.
- Bypasses of the protected-path guard.
- A model (or crafted file names) causing commands or paths outside a plan to run.
- Leaks of data the configured privacy level should have withheld.
- API keys ending up in config files, logs, sessions or plans.

We aim to acknowledge reports within a few days and will credit reporters who
want it.

## Supported versions

Only the latest release receives fixes.
