#!/usr/bin/env bash
set -euo pipefail

TOOLS=(
  bash
  curl
  wget
  jq
  python3
  dig
  nslookup
  host
  whois
  openssl
  nc
  nmap
  sqlmap
  nuclei
  httpx
  katana
  subfinder
)

echo "ONEX Tool Health Check"
echo "======================"

missing=0

for tool in "${TOOLS[@]}"; do
  if command -v "$tool" >/dev/null 2>&1; then
    path="$(command -v "$tool")"
    version="$($tool -version 2>/dev/null || $tool --version 2>/dev/null || true)"
    first_line="$(echo "$version" | head -n 1)"
    echo "[OK]      $tool -> $path ${first_line:+| $first_line}"
  else
    echo "[MISSING] $tool"
    missing=1
  fi
done

echo ""
echo "Nuclei template paths:"
for path in "${NUCLEI_TEMPLATES:-}" /root/nuclei-templates /usr/share/nuclei-templates; do
  if [ -n "$path" ] && [ -d "$path" ]; then
    echo "[OK]      $path"
  else
    echo "[MISSING] $path"
  fi
done

exit "$missing"
