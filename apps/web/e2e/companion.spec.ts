import fs from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { startLiveDaemon, type LiveDaemon } from './daemonFixture';

const SCREENSHOT_DIR = path.resolve(process.cwd(), 'test-results');

let daemon: LiveDaemon;
let seededProjectId = '';
let seededSessionId = '';
let seededWorkIds: string[] = [];

async function seedDaemonData(d: LiveDaemon) {
  const project = await d.localRPC<{ id: string; name: string }>(
    'project.register',
    {
      name: 'HoneyComb Core',
      rootPath: d.projectDir,
    },
  );
  seededProjectId = project.id;

  const session = await d.localRPC<{ id: string; title: string }>(
    'session.create',
    {
      projectId: seededProjectId,
      title: 'Gateway Protocol Audit',
    },
  );
  seededSessionId = session.id;

  await d.localRPC('session.send', {
    sessionId: seededSessionId,
    role: 'user',
    author: 'Operator',
    text: 'Check the remote gateway WebSocket handshake and summarize the frame format.',
  });

  await d.localRPC('session.send', {
    sessionId: seededSessionId,
    role: 'agent',
    author: 'HoneyComb Lead',
    text: [
      'The remote gateway accepts `/ws?auth=frame` and expects the device token as the first JSON frame:',
      '',
      '```json',
      '{ "type": "auth", "token": "<device-token>" }',
      '```',
      '',
      'Once acknowledged with `{ "type": "auth", "ok": true }`, sequenced events stream with `bootId` cursor tracking.',
    ].join('\n'),
  });

  const workSpecs = [
    {
      title: 'Verify WebSocket first-frame auth handshake',
      status: 'in_progress',
      priority: 'high',
      owner: 'lead-agent',
      objective:
        'Ensure browser clients authenticate over /ws?auth=frame without placing tokens in query strings.',
      acceptance: [
        'First JSON frame carries device bearer token',
        'Close code 4401 clears stored token',
      ],
      scopePaths: ['apps/web/src/lib/events.ts'],
      branchName: 'feat/web-pwa-companion-mvp',
    },
    {
      title: 'Add rAF coalescing for high-frequency streams',
      status: 'review',
      priority: 'normal',
      owner: 'web-worker',
      objective:
        'Batch rapid session.message and draft updates to one commit per animation frame.',
      acceptance: ['Zero redundant renders during streaming bursts'],
      scopePaths: ['apps/web/src/components/ChatView.tsx'],
    },
    {
      title: 'Audit zero-emoji compliance across PWA UI',
      status: 'open',
      priority: 'normal',
      owner: 'qa-bot',
      objective: 'Verify all icons use monochrome line-art SVGs.',
      acceptance: ['No Unicode emoji codepoints in apps/web/src'],
    },
    {
      title: 'Support offline PWA manifest install prompt',
      status: 'open',
      priority: 'low',
      objective: 'Serve valid manifest.webmanifest and maskable SVG icon.',
    },
    {
      title: 'Investigate Safari WASM fallback deprecation',
      status: 'blocked',
      priority: 'high',
      owner: 'mobile-lead',
      objective: 'Confirm frozen Go WASM bundle can be retired safely.',
    },
  ];

  const transitionPath: Record<string, string[]> = {
    open: [],
    in_progress: ['in_progress'],
    review: ['in_progress', 'review'],
    done: ['in_progress', 'review', 'done'],
    blocked: ['in_progress', 'blocked'],
  };

  seededWorkIds = [];
  for (const spec of workSpecs) {
    const created = await d.localRPC<{ workId: string; version?: number }>('work.create', {
      projectId: seededProjectId,
      title: spec.title,
      priority: spec.priority,
      owner: spec.owner,
      objective: spec.objective,
      acceptance: spec.acceptance,
      scopePaths: spec.scopePaths,
      branchName: spec.branchName ?? 'feat/web-pwa-companion-mvp',
      worktreePath: d.projectDir,
    });
    let version = created.version ?? 1;
    for (const nextStatus of transitionPath[spec.status] ?? []) {
      const updated = await d.localRPC<{ version?: number }>('work.update', {
        workId: created.workId,
        expectedVersion: version,
        status: nextStatus,
        worktreePath: d.projectDir,
        refreshBaseCommit: true,
        branchName: spec.branchName ?? 'feat/web-pwa-companion-mvp',
      });
      version = updated.version ?? version + 1;
    }
    seededWorkIds.push(created.workId);
  }
}

async function mintPairingCode(name: string): Promise<string> {
  const res = await daemon.localRPC<{ code: string }>('pairing.create', {
    name,
  });
  return res.code;
}

function attachErrorCollector(page: Page) {
  const consoleErrors: string[] = [];
  const pageErrors: string[] = [];
  page.on('console', (msg) => {
    if (msg.type() === 'error') {
      consoleErrors.push(msg.text());
    }
  });
  page.on('pageerror', (err) => {
    pageErrors.push(String(err));
  });
  return { consoleErrors, pageErrors };
}

test.beforeAll(async () => {
  fs.mkdirSync(SCREENSHOT_DIR, { recursive: true });
  daemon = await startLiveDaemon();
  await seedDaemonData(daemon);
});

test.afterAll(async () => {
  if (daemon) {
    await daemon.close();
  }
});

test('desktop (1280x800): pairing, chat, code copy, draft preservation, kanban, and dual themes', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  const { consoleErrors, pageErrors } = attachErrorCollector(page);

  // Verify PWA manifest is served cleanly from honeycombd -web-dir.
  const manifestRes = await page.request.get(`${daemon.baseURL}/manifest.webmanifest`);
  expect(manifestRes.status()).toBe(200);
  const manifest = (await manifestRes.json()) as { name?: string; display?: string };
  expect(manifest.name).toBe('HoneyComb Companion');
  expect(manifest.display).toBe('standalone');

  await page.goto(daemon.baseURL, { waitUntil: 'networkidle' });
  await expect(page.getByTestId('pairing-code-input')).toBeVisible();

  // Pair using a real one-time pairing code minted over local unix socket.
  const code = await mintPairingCode('Desktop Playwright');
  await page.getByTestId('pairing-code-input').fill(code);
  await page.getByTestId('device-name-input').fill('Desktop Playwright');
  await page.getByTestId('pair-submit-btn').click();

  // Live WebSocket stream should connect and show active seeded session.
  await expect(page.getByTestId('connection-status-pill')).toContainText('Live');
  await expect(page.getByTestId('active-session-title')).toContainText(
    'Gateway Protocol Audit',
  );

  // Seeded Markdown code block & copy button should render.
  const copyBtn = page.getByTestId('copy-code-btn').first();
  await expect(copyBtn).toBeVisible();
  await copyBtn.click();

  // Send a live message and confirm it appears in transcript.
  const composer = page.getByTestId('chat-composer-input');
  await composer.fill('Confirmed: frame auth is verified.');
  await page.getByTestId('chat-send-btn').click();
  await expect(page.getByTestId('chat-transcript')).toContainText(
    'Confirmed: frame auth is verified.',
  );
  await expect(composer).toHaveValue('');

  // Verify draft preservation when session.send fails once.
  let failOnce = true;
  await page.route('**/rpc', async (route) => {
    const body = route.request().postData() ?? '';
    if (failOnce && body.includes('"session.send"')) {
      failOnce = false;
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: 999,
          error: { code: -32603, message: 'Simulated transient delivery failure' },
        }),
      });
      return;
    }
    await route.continue();
  });

  await composer.fill('Draft that must survive failure');
  await page.getByTestId('chat-send-btn').click();
  await expect(page.getByTestId('chat-send-error')).toBeVisible();
  await expect(composer).toHaveValue('Draft that must survive failure');
  await page.unroute('**/rpc');
  await composer.fill('');

  // Capture Desktop Midnight Plum Dark chat screenshot.
  await page.screenshot({
    path: path.join(SCREENSHOT_DIR, 'desktop-dark-chat.png'),
  });

  // Switch to Task Kanban Board & inspect card detail drawer.
  await page.getByTestId('nav-desktop-board').click();
  await expect(page.getByTestId('kanban-view')).toBeVisible();
  await expect(page.getByTestId('kanban-readonly-notice')).toContainText(
    'Read-only view on this device',
  );
  await expect(page.getByTestId('kanban-col-in_progress')).toContainText(
    'Verify WebSocket first-frame auth handshake',
  );
  await expect(page.getByTestId('kanban-col-review')).toContainText(
    'Add rAF coalescing for high-frequency streams',
  );
  await expect(page.getByTestId('kanban-col-open')).toContainText(
    'Audit zero-emoji compliance across PWA UI',
  );
  await expect(page.getByTestId('kanban-col-blocked')).toContainText(
    'Investigate Safari WASM fallback deprecation',
  );

  await page.screenshot({
    path: path.join(SCREENSHOT_DIR, 'desktop-dark-board.png'),
  });

  await page.getByTestId(`work-card-${seededWorkIds[0]}`).click();
  await expect(page.getByTestId('work-detail-drawer')).toBeVisible();
  await expect(page.getByTestId('work-detail-title')).toContainText(
    'Verify WebSocket first-frame auth handshake',
  );
  await expect(page.getByTestId('work-detail-drawer')).toContainText(
    'First JSON frame carries device bearer token',
  );
  await page.getByTestId('work-detail-close').click();
  await expect(page.getByTestId('work-detail-drawer')).toBeHidden();

  // Switch theme to Daylight Honeycomb and capture light chat screenshot.
  await page.getByTestId('nav-desktop-chat').click();
  await page.getByTestId('theme-toggle-desktop').click();
  await expect(page.locator('html')).toHaveAttribute(
    'data-theme',
    'daylight-honeycomb',
  );
  await page.screenshot({
    path: path.join(SCREENSHOT_DIR, 'desktop-light-chat.png'),
    animations: 'disabled',
  });

  expect(consoleErrors).toEqual([]);
  expect(pageErrors).toEqual([]);
});

test('mobile (390x844): pairing, responsive drawer, new session, kanban, zero overflow', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const { consoleErrors, pageErrors } = attachErrorCollector(page);

  await page.goto(daemon.baseURL, { waitUntil: 'networkidle' });
  const code = await mintPairingCode('Mobile Playwright');
  await page.getByTestId('pairing-code-input').fill(code);
  await page.getByTestId('device-name-input').fill('Mobile Playwright');
  await page.getByTestId('pair-submit-btn').click();

  await expect(page.getByTestId('connection-status-pill')).toContainText('Live');
  await expect(page.getByTestId('active-session-title')).toBeVisible();

  // Verify zero horizontal overflow on mobile viewport.
  const hasOverflowChat = await page.evaluate(
    () => document.documentElement.scrollWidth > window.innerWidth + 1,
  );
  expect(hasOverflowChat).toBe(false);

  await page.screenshot({
    path: path.join(SCREENSHOT_DIR, 'mobile-dark-chat.png'),
  });

  // Open mobile drawer and create a new session in the registered project.
  await page.getByTestId('mobile-drawer-btn').click();
  await page.getByRole('button', { name: 'New' }).click();
  await expect(page.getByTestId('new-session-dialog')).toBeVisible();
  await expect(page.getByTestId('new-session-agent-select')).toBeVisible();
  await page.getByTestId('new-session-title-input').fill('Mobile Quick Check');
  await page.getByTestId('confirm-new-session-btn').click();
  await expect(page.getByTestId('active-session-title')).toContainText(
    'Mobile Quick Check',
  );

  // Switch to Board via mobile bottom navigation bar.
  await page.getByTestId('nav-mobile-board').click();
  await expect(page.getByTestId('kanban-view')).toBeVisible();

  const hasOverflowBoard = await page.evaluate(
    () => document.documentElement.scrollWidth > window.innerWidth + 1,
  );
  expect(hasOverflowBoard).toBe(false);

  await page.screenshot({
    path: path.join(SCREENSHOT_DIR, 'mobile-dark-board.png'),
  });

  // Switch to Connection tab and confirm device metadata renders.
  await page.getByTestId('nav-mobile-connection').click();
  await expect(page.getByTestId('connection-panel')).toContainText(
    'Mobile Playwright',
  );

  expect(consoleErrors).toEqual([]);
  expect(pageErrors).toEqual([]);
});

test('streaming session.state updates and in-flight draft preservation', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  const { consoleErrors, pageErrors } = attachErrorCollector(page);

  let serverSocket:
    | { send: (data: string) => void }
    | null = null;
  let streamingDraft = '';

  await page.routeWebSocket(/\/ws\?/, (ws) => {
    const server = ws.connectToServer();
    serverSocket = {
      send: (data: string) => ws.send(data),
    };
    ws.onMessage((message) => {
      server.send(message);
    });
    server.onMessage((message) => {
      ws.send(message);
    });
  });

  await page.route('**/rpc', async (route) => {
    const body = route.request().postData() ?? '';
    if (body.includes('"session.state"') && streamingDraft) {
      const parsed = JSON.parse(body) as { id?: number | string };
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          jsonrpc: '2.0',
          id: parsed.id ?? 1,
          result: {
            sessionId: seededSessionId,
            agentName: 'HoneyComb Lead',
            status: 'running',
            draft: streamingDraft,
            turn: {
              id: 'turn-live',
              sessionId: seededSessionId,
              title: 'Gateway audit',
              status: 'running',
              durationMs: 2400,
              steps: [
                {
                  id: 'step-read',
                  label: 'Read gateway client',
                  toolName: 'read_file',
                  status: 'completed',
                  durationMs: 800,
                  filePath: 'apps/web/src/lib/gateway.ts',
                  input: '{"path":"apps/web/src/lib/gateway.ts"}',
                  output: 'export class GatewayClient {}',
                },
                {
                  id: 'step-patch',
                  label: 'Patch gateway client',
                  toolName: 'apply_patch',
                  status: 'completed',
                  durationMs: 1600,
                  filePath: 'apps/web/src/lib/gateway.ts',
                  diff: '@@ -1,1 +1,2 @@\n+const guarded = true;',
                },
              ],
            },
          },
        }),
      });
      return;
    }
    await route.continue();
  });

  await page.goto(daemon.baseURL, { waitUntil: 'networkidle' });
  const code = await mintPairingCode('Stream Playwright');
  await page.getByTestId('pairing-code-input').fill(code);
  await page.getByTestId('device-name-input').fill('Stream Playwright');
  await page.getByTestId('pair-submit-btn').click();

  await expect(page.getByTestId('connection-status-pill')).toContainText('Live');
  await expect(page.getByTestId('active-session-title')).toContainText(
    'Gateway Protocol Audit',
  );

  // Trigger a live session.state event and confirm the streaming draft renders.
  streamingDraft = 'Live streaming chunk from session.state event';
  expect(serverSocket).not.toBeNull();
  serverSocket!.send(
    JSON.stringify({
      seq: 9001,
      type: 'session.state',
      payload: { sessionId: seededSessionId },
      timestamp: new Date().toISOString(),
    }),
  );
  await expect(page.getByTestId('streaming-draft')).toContainText(
    'Live streaming chunk from session.state event',
  );

  // The running turn renders as a collapsed work group whose steps open into
  // their input, output and diff.
  await expect(page.getByTestId('turn-work-group-toggle')).toContainText('2 steps');
  await page.getByTestId('turn-work-group-toggle').click();
  await expect(page.getByTestId('turn-work-step-list')).toBeVisible();
  await page.getByTestId('turn-work-step-toggle-0').click();
  await expect(page.getByTestId('turn-work-step-detail-0')).toContainText(
    'export class GatewayClient {}',
  );
  await page.getByTestId('turn-work-step-toggle-1').click();
  await expect(page.getByTestId('turn-work-step-detail-1')).toContainText(
    'const guarded = true;',
  );

  // A running session offers the steering controls next to the composer.
  await expect(page.getByTestId('chat-steer-hint')).toBeVisible();

  // Clear mock streaming state and verify newly typed draft survives an in-flight send.
  streamingDraft = '';
  serverSocket!.send(
    JSON.stringify({
      seq: 9002,
      type: 'session.updated',
      payload: { sessionId: seededSessionId },
      timestamp: new Date().toISOString(),
    }),
  );
  await expect(page.getByTestId('streaming-draft')).toBeHidden();

  let releaseSend!: () => void;
  const sendHeld = new Promise<void>((resolve) => {
    releaseSend = resolve;
  });
  let heldOnce = true;
  await page.route('**/rpc', async (route) => {
    const body = route.request().postData() ?? '';
    if (heldOnce && body.includes('"session.send"')) {
      heldOnce = false;
      await sendHeld;
    }
    await route.continue();
  });

  const composer = page.getByTestId('chat-composer-input');
  await composer.fill('First message');
  await page.getByTestId('chat-send-btn').click();

  // While the first send is still in flight, type a brand new draft.
  await composer.fill('Follow-up typed while sending');
  releaseSend();

  await expect(page.getByTestId('chat-transcript')).toContainText(
    'First message',
  );
  await expect(composer).toHaveValue('Follow-up typed while sending');

  await page.unroute('**/rpc');
  expect(consoleErrors).toEqual([]);
  expect(pageErrors).toEqual([]);
});

test('daemon restart with new bootId rewinds cursor and replays all new events', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  const { consoleErrors, pageErrors } = attachErrorCollector(page);

  await page.goto(daemon.baseURL, { waitUntil: 'networkidle' });
  const code = await mintPairingCode('Restart Playwright');
  await page.getByTestId('pairing-code-input').fill(code);
  await page.getByTestId('device-name-input').fill('Restart Playwright');
  await page.getByTestId('pair-submit-btn').click();

  await expect(page.getByTestId('connection-status-pill')).toContainText('Live');
  await expect(page.getByTestId('active-session-title')).toContainText(
    'Gateway Protocol Audit',
  );

  // Record bootId before restart and advance the event cursor on boot #1.
  const healthBefore = await daemon.localRPC<{ bootId: string }>('system.health');
  await daemon.localRPC('session.send', {
    sessionId: seededSessionId,
    role: 'agent',
    author: 'HoneyComb Lead',
    text: 'Pre-restart event marker',
  });
  await expect(page.getByTestId('chat-transcript')).toContainText(
    'Pre-restart event marker',
  );

  // Restart honeycombd on the same address/dataDir -> brand new bootId, seq resets to 1.
  await daemon.restart();
  const healthAfter = await daemon.localRPC<{ bootId: string }>('system.health');
  expect(healthAfter.bootId).toBeTruthy();
  expect(healthAfter.bootId).not.toBe(healthBefore.bootId);

  // Emit early events on the new boot immediately after restart.
  const postRestartMessages = [
    'Post-restart event #1 (must not be skipped)',
    'Post-restart event #2 (bootId cursor reset)',
    'Post-restart event #3 (replay complete)',
  ];
  for (const text of postRestartMessages) {
    await daemon.localRPC('session.send', {
      sessionId: seededSessionId,
      role: 'agent',
      author: 'HoneyComb Lead',
      text,
    });
  }

  // Browser reconnects, detects new bootId, rewinds cursor to 0, and receives all events.
  await expect(page.getByTestId('connection-status-pill')).toContainText('Live', {
    timeout: 20_000,
  });
  for (const text of postRestartMessages) {
    await expect(page.getByTestId('chat-transcript')).toContainText(text, {
      timeout: 20_000,
    });
  }

  expect(consoleErrors).toEqual([]);
  expect(pageErrors).toEqual([]);
});
