# Operations & Incident Response

Keep services healthy and respond to incidents without making things worse.

## When to load this stage

Something is broken in a running environment, or monitoring needs attention.

## Practices

- Verify the environment and identity relevant to the action, using the repository's operational and deployment rules for its systems.
- Diagnose read-only by default. Confirm authorization before any write to a running environment; keep writes to the minimum that mitigates.
- Preserve operational evidence (logs, metrics, traces, events, and a timeline) before changing anything.
- Mitigate first, then find root cause. Rolling back or switching off a feature flag usually beats a hot fix.
- For a declared incident: one owner, a severity level, regular status updates, and a written timeline.
- Route the code repair back through the ticket and the normal delivery stages, starting at `04-implementation.md`.
- After resolution, write a blameless postmortem and turn its action items into tickets.
- Use the service's existing objectives, indicators, alerts, and runbooks when present. Propose missing signals as follow-up work when needed.
- Put bounds on polling, log queries, and output.

## Security

- Handle security incidents in phases: contain, eradicate, recover, then review.
- Rotate any exposed credentials immediately.
- Preserve audit logs.
- Triage vulnerability reports by severity, and coordinate disclosure.

Read `../SECURITY.md` when the task touches authentication, data, infrastructure, or agent tooling.

## Exit criteria

The incident is mitigated, evidence is preserved, follow-up work is ticketed, and code fixes are routed back to Implementation. Next stage: `09-closure.md` (Closure & Reporting).

## References

- Google SRE book: monitoring, incident management, postmortem culture.
- NIST SP 800-61: computer security incident handling.
- NIST SP 800-218 (SSDF) RV.1 to RV.3: respond to vulnerabilities.
