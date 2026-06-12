FROM vxcontrol/kali-linux:latest

ENV DEBIAN_FRONTEND=noninteractive
ENV PATH="/root/go/bin:/usr/local/go/bin:${PATH}"
ENV NUCLEI_TEMPLATES="/root/nuclei-templates"
ENV ONEX_DISABLE_RUNTIME_INSTALLS="true"
ENV ONEX_RUNTIME_IMAGE_VERSION="onex-runtime:latest"

COPY scripts/onex-tool-healthcheck.sh /app/scripts/onex-tool-healthcheck.sh

RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    curl \
    wget \
    git \
    jq \
    unzip \
    tar \
    gzip \
    xz-utils \
    bash \
    coreutils \
    procps \
    iproute2 \
    iputils-ping \
    dnsutils \
    whois \
    netcat-openbsd \
    openssl \
    nmap \
    python3 \
    python3-pip \
    python3-venv \
    python3-requests \
    python3-bs4 \
    python3-lxml \
    sqlmap \
    golang-go \
    && rm -rf /var/lib/apt/lists/*

RUN chmod +x /app/scripts/onex-tool-healthcheck.sh \
    && go install github.com/projectdiscovery/httpx/cmd/httpx@latest \
    && go install github.com/projectdiscovery/nuclei/v3/cmd/nuclei@latest \
    && go install github.com/projectdiscovery/katana/cmd/katana@latest \
    && go install github.com/projectdiscovery/subfinder/v2/cmd/subfinder@latest \
    && nuclei -update-templates || true

RUN if [ -d /root/nuclei-templates ] && [ ! -e /usr/share/nuclei-templates ]; then \
      mkdir -p /usr/share && ln -s /root/nuclei-templates /usr/share/nuclei-templates; \
    fi \
    && /app/scripts/onex-tool-healthcheck.sh
