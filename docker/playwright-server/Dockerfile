# syntax=docker/dockerfile:1

# Use the official Playwright image — Chromium, Firefox, WebKit + all system deps pre-installed
FROM mcr.microsoft.com/playwright:v1.44.0-jammy

WORKDIR /app

# Copy dependency manifest first for layer caching
COPY package.json ./

# Install Node dependencies (no devDeps)
RUN npm install --omit=dev

# Install Chromium browser (already available in the base image, but make sure)
RUN npx playwright install chromium

# Copy application source
COPY server.js ./

# Screenshot output directory (mount a volume here in docker-compose)
RUN mkdir -p /screenshots

EXPOSE 3001

ENV PLAYWRIGHT_PORT=3001
ENV SCREENSHOT_DIR=/screenshots

CMD ["node", "server.js"]
