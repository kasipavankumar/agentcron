# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately through
[GitHub security advisories](https://github.com/kasipavankumar/agentcron/security/advisories/new),
not in a public issue.

Include the agentcron version (`agentcron version`), your OS, and steps to
reproduce. I'll acknowledge the report and keep you updated until it's
fixed.

## Supported versions

agentcron is pre-1.0. Fixes go into the latest release only.

## Scope

agentcron runs agents with your credentials and without supervision, so these
are in scope:

- a scheduled run creating, changing or starting jobs (agentcron is meant to
  refuse this)
- a run getting more permissions than its profile (`read` / `edit`) allows
- jobs being scheduled from anything other than `agentcron create`, such as
  the contents of a cloned repository
- agentcron leaking secrets, such as tokens from `config.yaml` or job `env`,
  into logs, notifications or other users' reach

Out of scope:

- anything an agent does in a job you gave `full` permissions (that profile
  turns off sandboxing and permission checks by design)
- vulnerabilities in Claude Code or Codex themselves. Report those to
  [Anthropic](https://www.anthropic.com/responsible-disclosure-policy) or
  [OpenAI](https://openai.com/security/disclosure/).
