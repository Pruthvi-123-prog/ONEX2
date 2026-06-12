# ONEX Mythos Architecture

ONEX Mythos extends PentAGI instead of replacing it because PentAGI already provides the multi-agent runtime, Docker execution model, browser/search tooling, persistent memory, and API/UI surfaces needed for autonomous web pentesting.

The ONEX layer changes the workflow from scanner-first to hypothesis-first:

1. `http_extract` performs native HTTP retrieval and structured parsing.
2. `attack_surface_map` converts extracted pages into a reusable attack graph.
3. `hypothesis_board` tracks what is worth testing next and what has already been eliminated.
4. `dast_probe` performs controlled active validation.
5. `evidence_record` and `finding_submit` separate raw proof from final findings.
6. `report_gate` produces terminal-friendly reports even when the scan was partial.

This keeps the system aggressive for authorized lab targets while reducing brittle shell scraping, repeated dead-end checks, and scanner-only conclusions.
