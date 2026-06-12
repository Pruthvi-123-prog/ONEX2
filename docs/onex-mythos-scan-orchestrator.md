# ONEX Mythos Scan Orchestrator

The scan orchestrator decides when scanners should run based on phase and signal, instead of launching them blindly.

Current phases:

- `tech_fingerprint`
- `surface_expansion`
- `vuln_detection`
- `amplification`

Examples:

- `httpx` and `nikto` early for fingerprinting
- `katana` and directory fuzzing during surface expansion
- `wpscan` only after WordPress detection
- `sqlmap` only after SQLi signal
- `dalfox` after reflection or XSS signals
- `nuclei` as a validation amplifier rather than the sole source of truth

This keeps ONEX Mythos aggressive, but more deliberate than the original scanner-first flow.
