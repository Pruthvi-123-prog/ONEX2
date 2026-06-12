# ONEX Mythos NVIDIA NIM Provider

ONEX Mythos now includes a dedicated `nvidia_nim` provider package under `backend/pkg/providers/nvidia/`.

It uses the OpenAI-compatible NVIDIA NIM endpoint with:

- `NVIDIA_NIM_API_KEY`
- `NVIDIA_NIM_BASE_URL`
- `NVIDIA_NIM_MODEL`

The provider follows the same contract as the built-in OpenAI-style providers:

- embedded `config.yml` for per-agent defaults
- embedded `models.yml` for model inventory
- standard PentAGI provider controller integration
- `Model`, `Call`, `CallEx`, `CallWithTools`, and tool-call template support

This keeps NVIDIA NIM usable as a first-class backend without forking the rest of PentAGI's provider stack.
