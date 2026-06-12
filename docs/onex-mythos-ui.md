# ONEX Mythos UI Direction

The backend now exposes the structured state needed for the ONEX interface model:

- attack surface maps
- hypothesis board entries
- evidence records
- finding submissions
- final report snapshots

These structures are intended to back future frontend panels such as:

- ONEX Attack Board
- Evidence Timeline
- Hypothesis Queue
- Tool Recovery Log
- Findings Console

Even before the dedicated UI panels are built, the data model is now present in the backend so the frontend can render those views without inventing a second state system.
