# ONEX Mythos Authflow Fast Path

The authflow fast path is aimed at ERP, student portal, admissions, OTP, and reset-heavy targets.

Detection focuses on:

- login forms
- password reset flows
- OTP indicators
- identifier parameters such as roll numbers, enrollment IDs, employee codes, and application IDs

The generated probes prioritize:

- reset enumeration
- OTP rate-limit and bypass checks
- identifier-based IDOR hypotheses

The implementation is intentionally bounded so the agent does not spiral into unbounded synthetic-ID brute force unless a real enumeration signal appears first.
