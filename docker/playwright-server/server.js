/**
 * ONEX2 Playwright Browser Server
 * -------------------------------
 * Flow-scoped REST API wrapping Playwright Chromium sessions.
 */

const express = require('express');
const fs = require('fs');
const path = require('path');
const { chromium } = require('playwright');

const PORT = Number.parseInt(process.env.PLAYWRIGHT_PORT || '3001', 10);
const SCREENSHOT_DIR = process.env.SCREENSHOT_DIR || '/screenshots';
const VIEWPORT_WIDTH = 1280;
const VIEWPORT_HEIGHT = 720;
const SESSION_TTL_MS = 30 * 60 * 1000;
const CLEANUP_INTERVAL_MS = 5 * 60 * 1000;

const app = express();
app.use(express.json({ limit: '10mb' }));

/** @type {Map<string, {
 *   id: string,
 *   browser: import('playwright').Browser,
 *   context: import('playwright').BrowserContext,
 *   page: import('playwright').Page,
 *   cursorX: number,
 *   cursorY: number,
 *   bootstrapped: boolean,
 *   lastActivity: number,
 *   lastError: string
 * }>} */
const sessions = new Map();

fs.mkdirSync(SCREENSHOT_DIR, { recursive: true });

function touchSession(session) {
  session.lastActivity = Date.now();
}

async function createSession(id) {
  const browser = await chromium.launch({
    headless: true,
    args: [
      '--no-sandbox',
      '--disable-setuid-sandbox',
      '--disable-dev-shm-usage',
      `--window-size=${VIEWPORT_WIDTH},${VIEWPORT_HEIGHT}`,
    ],
  });

  const context = await browser.newContext({
    viewport: { width: VIEWPORT_WIDTH, height: VIEWPORT_HEIGHT },
    userAgent:
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 ' +
      '(KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36',
    ignoreHTTPSErrors: true,
  });

  const page = await context.newPage();
  const session = {
    id,
    browser,
    context,
    page,
    cursorX: 0,
    cursorY: 0,
    bootstrapped: false,
    lastActivity: Date.now(),
    lastError: '',
  };

  sessions.set(id, session);
  return session;
}

async function getSession(id, { createIfMissing = false } = {}) {
  let session = sessions.get(id);
  if (!session && createIfMissing) {
    session = await createSession(id);
  }
  if (session) {
    touchSession(session);
  }
  return session;
}

async function closeSession(id) {
  const session = sessions.get(id);
  if (!session) {
    return false;
  }

  sessions.delete(id);

  try {
    await session.page.close();
  } catch (_) {
    /* ignore */
  }
  try {
    await session.context.close();
  } catch (_) {
    /* ignore */
  }
  try {
    await session.browser.close();
  } catch (_) {
    /* ignore */
  }

  return true;
}

async function cleanupIdleSessions() {
  const cutoff = Date.now() - SESSION_TTL_MS;
  const closers = [];

  for (const [id, session] of sessions.entries()) {
    if (session.lastActivity < cutoff) {
      closers.push(closeSession(id));
    }
  }

  await Promise.allSettled(closers);
}

setInterval(() => {
  cleanupIdleSessions().catch((err) => {
    console.error('[cleanup] failed to cleanup browser sessions:', err.message);
  });
}, CLEANUP_INTERVAL_MS);

function currentURL(session) {
  try {
    return session.page.url() || 'about:blank';
  } catch (_) {
    return 'about:blank';
  }
}

async function safeTitle(session) {
  try {
    return await session.page.title();
  } catch (_) {
    return '';
  }
}

async function captureScreenshot(session) {
  const buffer = await session.page.screenshot({ fullPage: false, type: 'png' });
  const filename = `session-${session.id}-${Date.now()}.png`;
  fs.writeFileSync(path.join(SCREENSHOT_DIR, filename), buffer);
  return {
    base64: buffer.toString('base64'),
    filename,
  };
}

async function navigateSession(session, targetURL) {
  await session.page.goto(targetURL, { waitUntil: 'domcontentloaded', timeout: 30_000 });
  await session.page.waitForTimeout(800);
  session.bootstrapped = currentURL(session) !== 'about:blank';
  session.lastError = '';
  touchSession(session);
}

async function buildPayload(session, extra = {}) {
  const payload = {
    success: extra.success ?? true,
    connected: Boolean(session),
    bootstrapped: session ? session.bootstrapped : false,
    url: session ? currentURL(session) : 'about:blank',
    title: session ? await safeTitle(session) : '',
    cursor: {
      x: session ? session.cursorX : 0,
      y: session ? session.cursorY : 0,
    },
  };

  if (session && session.lastError) {
    payload.lastError = session.lastError;
  }

  return { ...payload, ...extra };
}

function wrapSession(handler, options = {}) {
  return async (req, res) => {
    const sessionID = String(req.params.id || '').trim();
    if (!sessionID) {
      return res.status(400).json({
        success: false,
        connected: false,
        error: 'session id is required',
      });
    }

    try {
      const session = await getSession(sessionID, { createIfMissing: options.createIfMissing });
      if (!session) {
        return res.json(await buildPayload(null));
      }

      const result = await handler(session, req, res);
      if (result !== undefined) {
        res.json(result);
      }
    } catch (err) {
      const session = sessions.get(sessionID) || null;
      if (session) {
        session.lastError = err.message;
      }

      console.error(`[error][session ${sessionID}]`, err.message);

      let screenshot = '';
      if (session) {
        try {
          const snap = await captureScreenshot(session);
          screenshot = snap.base64;
        } catch (_) {
          /* ignore */
        }
      }

      res.json(
        await buildPayload(session, {
          success: false,
          error: err.message,
          screenshot,
        }),
      );
    }
  };
}

app.get('/health', (_req, res) => {
  res.json({ ok: true, sessions: sessions.size });
});

app.post(
  '/session/:id/init',
  wrapSession(
    async (session, req) => {
      const targetURL = typeof req.body?.url === 'string' ? req.body.url.trim() : '';
      const shouldNavigate =
        targetURL &&
        (!session.bootstrapped || currentURL(session) === 'about:blank' || req.body?.force === true);

      if (shouldNavigate) {
        await navigateSession(session, targetURL);
      } else if (!targetURL) {
        session.lastError = '';
      }

      return buildPayload(session);
    },
    { createIfMissing: true },
  ),
);

app.get('/session/:id/state', wrapSession(async (session) => buildPayload(session)));

app.delete('/session/:id', async (req, res) => {
  const sessionID = String(req.params.id || '').trim();
  if (!sessionID) {
    return res.status(400).json({
      success: false,
      connected: false,
      error: 'session id is required',
    });
  }

  await closeSession(sessionID);
  res.json({
    success: true,
    connected: false,
    bootstrapped: false,
    url: 'about:blank',
    title: '',
    cursor: { x: 0, y: 0 },
  });
});

app.get(
  '/session/:id/url',
  wrapSession(async (session) => buildPayload(session), { createIfMissing: true }),
);

app.get(
  '/session/:id/screenshot',
  wrapSession(
    async (session) => {
      const { base64, filename } = await captureScreenshot(session);
      return buildPayload(session, {
        screenshot: base64,
        filename,
      });
    },
    { createIfMissing: true },
  ),
);

app.get(
  '/session/:id/html',
  wrapSession(
    async (session) =>
      buildPayload(session, {
        html: (await session.page.content()).slice(0, 100_000),
      }),
    { createIfMissing: true },
  ),
);

app.post(
  '/session/:id/navigate',
  wrapSession(
    async (session, req) => {
      const targetURL = typeof req.body?.url === 'string' ? req.body.url.trim() : '';
      if (!targetURL) {
        return buildPayload(session, { success: false, error: 'url is required' });
      }

      await navigateSession(session, targetURL);
      const { base64, filename } = await captureScreenshot(session);

      return buildPayload(session, {
        screenshot: base64,
        filename,
      });
    },
    { createIfMissing: true },
  ),
);

app.post(
  '/session/:id/click',
  wrapSession(
    async (session, req) => {
      const { selector, x, y } = req.body || {};

      if (selector) {
        const locator = session.page.locator(selector).first();
        const box = await locator.boundingBox().catch(() => null);
        if (box) {
          session.cursorX = Math.round(box.x + box.width / 2);
          session.cursorY = Math.round(box.y + box.height / 2);
        }
        await locator.click({ timeout: 10_000 });
      } else if (x !== undefined && y !== undefined) {
        session.cursorX = x;
        session.cursorY = y;
        await session.page.mouse.click(x, y);
      } else {
        return buildPayload(session, { success: false, error: 'selector or x,y required' });
      }

      await session.page.waitForTimeout(600);
      session.bootstrapped = currentURL(session) !== 'about:blank';
      session.lastError = '';

      const { base64, filename } = await captureScreenshot(session);
      return buildPayload(session, {
        screenshot: base64,
        filename,
      });
    },
    { createIfMissing: true },
  ),
);

app.post(
  '/session/:id/type',
  wrapSession(
    async (session, req) => {
      const { text, selector } = req.body || {};
      if (!text) {
        return buildPayload(session, { success: false, error: 'text is required' });
      }

      if (selector) {
        await session.page.locator(selector).first().fill(text, { timeout: 10_000 });
      } else {
        await session.page.keyboard.type(text, { delay: 40 });
      }

      await session.page.waitForTimeout(400);
      session.bootstrapped = currentURL(session) !== 'about:blank';
      session.lastError = '';

      const { base64, filename } = await captureScreenshot(session);
      return buildPayload(session, {
        screenshot: base64,
        filename,
      });
    },
    { createIfMissing: true },
  ),
);

app.post(
  '/session/:id/hover',
  wrapSession(
    async (session, req) => {
      const { selector, x, y } = req.body || {};

      if (selector) {
        const locator = session.page.locator(selector).first();
        const box = await locator.boundingBox().catch(() => null);
        if (box) {
          session.cursorX = Math.round(box.x + box.width / 2);
          session.cursorY = Math.round(box.y + box.height / 2);
        }
        await locator.hover({ timeout: 10_000 });
      } else if (x !== undefined && y !== undefined) {
        session.cursorX = x;
        session.cursorY = y;
        await session.page.mouse.move(x, y);
      } else {
        return buildPayload(session, { success: false, error: 'selector or x,y required' });
      }

      session.bootstrapped = currentURL(session) !== 'about:blank';
      session.lastError = '';

      const { base64, filename } = await captureScreenshot(session);
      return buildPayload(session, {
        screenshot: base64,
        filename,
      });
    },
    { createIfMissing: true },
  ),
);

app.post(
  '/session/:id/scroll',
  wrapSession(
    async (session, req) => {
      const { dy, dx, direction } = req.body || {};

      let deltaY = typeof dy === 'number' ? dy : null;
      let deltaX = typeof dx === 'number' ? dx : 0;

      // Allow a natural-language direction as an alternative to raw deltas.
      if (deltaY === null && typeof direction === 'string') {
        switch (direction.toLowerCase()) {
          case 'up':
            deltaY = -600;
            break;
          case 'down':
            deltaY = 600;
            break;
          case 'top':
            deltaY = -100000;
            break;
          case 'bottom':
            deltaY = 100000;
            break;
          default:
            deltaY = 600;
        }
      }

      if (deltaY === null) {
        deltaY = 600;
      }

      await session.page.mouse.wheel(deltaX, deltaY);
      await session.page.waitForTimeout(400);
      session.bootstrapped = currentURL(session) !== 'about:blank';
      session.lastError = '';

      const { base64, filename } = await captureScreenshot(session);
      return buildPayload(session, {
        screenshot: base64,
        filename,
      });
    },
    { createIfMissing: true },
  ),
);

app.post(
  '/session/:id/upload',
  wrapSession(
    async (session, req) => {
      const { filePath, selector } = req.body || {};
      if (!filePath) {
        return buildPayload(session, { success: false, error: 'filePath is required' });
      }

      const fileInput = session.page.locator(selector || 'input[type=file]').first();
      await fileInput.setInputFiles(filePath, { timeout: 15_000 });
      await session.page.waitForTimeout(500);
      session.bootstrapped = currentURL(session) !== 'about:blank';
      session.lastError = '';

      const { base64, filename } = await captureScreenshot(session);
      return buildPayload(session, {
        screenshot: base64,
        filename,
      });
    },
    { createIfMissing: true },
  ),
);

app.post(
  '/session/:id/evaluate',
  wrapSession(
    async (session, req) => {
      const expression = typeof req.body?.expression === 'string' ? req.body.expression : '';
      if (!expression) {
        return buildPayload(session, { success: false, error: 'expression is required' });
      }

      const result = await session.page.evaluate(expression);
      session.lastError = '';
      session.bootstrapped = currentURL(session) !== 'about:blank';

      return buildPayload(session, {
        result: JSON.stringify(result),
      });
    },
    { createIfMissing: true },
  ),
);

app.post(
  '/session/:id/press',
  wrapSession(
    async (session, req) => {
      const key = typeof req.body?.key === 'string' ? req.body.key : '';
      if (!key) {
        return buildPayload(session, { success: false, error: 'key is required' });
      }

      await session.page.keyboard.press(key);
      await session.page.waitForTimeout(300);
      session.bootstrapped = currentURL(session) !== 'about:blank';
      session.lastError = '';

      const { base64, filename } = await captureScreenshot(session);
      return buildPayload(session, {
        screenshot: base64,
        filename,
      });
    },
    { createIfMissing: true },
  ),
);

app.post(
  '/session/:id/reset',
  wrapSession(
    async (session) => {
      await session.page.goto('about:blank');
      session.cursorX = 0;
      session.cursorY = 0;
      session.bootstrapped = false;
      session.lastError = '';

      return buildPayload(session);
    },
    { createIfMissing: true },
  ),
);

app.use('/files', express.static(SCREENSHOT_DIR));

app.listen(PORT, '0.0.0.0', () => {
  console.log(`[ONEX2 Browser Server] Listening on http://0.0.0.0:${PORT}`);
});
