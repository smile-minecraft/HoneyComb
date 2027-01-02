import { execFileSync, spawn, type ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import http from 'node:http';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';

export interface LiveDaemon {
  baseURL: string;
  socketPath: string;
  dataDir: string;
  projectDir: string;
  baseCommit: string;
  localRPC: <T = unknown>(method: string, params?: unknown) => Promise<T>;
  restart: () => Promise<void>;
  close: () => Promise<void>;
}

function getFreePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.unref();
    server.on('error', reject);
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      if (!addr || typeof addr === 'string') {
        server.close(() => reject(new Error('failed to allocate free port')));
        return;
      }
      const { port } = addr;
      server.close(() => resolve(port));
    });
  });
}

function callUnixRPC<T = unknown>(
  socketPath: string,
  method: string,
  params?: unknown,
): Promise<T> {
  return new Promise((resolve, reject) => {
    const payload = JSON.stringify({
      jsonrpc: '2.0',
      method,
      params: params ?? {},
      id: Date.now(),
    });
    const req = http.request(
      {
        socketPath,
        path: '/rpc',
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Content-Length': Buffer.byteLength(payload),
        },
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on('data', (c: Buffer) => chunks.push(c));
        res.on('end', () => {
          const text = Buffer.concat(chunks).toString('utf8');
          try {
            const parsed = JSON.parse(text) as {
              result?: T;
              error?: { code: number; message: string };
            };
            if (parsed.error) {
              reject(
                new Error(
                  `local RPC ${method} failed (${parsed.error.code}): ${parsed.error.message}`,
                ),
              );
              return;
            }
            resolve(parsed.result as T);
          } catch (err) {
            reject(
              new Error(
                `local RPC ${method} invalid JSON (${res.statusCode}): ${text} (${String(err)})`,
              ),
            );
          }
        });
      },
    );
    req.on('error', reject);
    req.write(payload);
    req.end();
  });
}

async function waitForHealth(baseURL: string, timeoutMs = 15_000): Promise<void> {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const res = await fetch(`${baseURL}/healthz`);
      if (res.ok) {
        const body = (await res.json()) as { ok?: boolean };
        if (body.ok) return;
      }
    } catch {
      // Daemon still booting.
    }
    await new Promise((r) => setTimeout(r, 120));
  }
  throw new Error(`honeycombd at ${baseURL} did not become healthy within ${timeoutMs}ms`);
}

export async function startLiveDaemon(): Promise<LiveDaemon> {
  const webRoot = path.resolve(process.cwd());
  const repoRoot = path.resolve(webRoot, '../..');
  const distDir = path.join(webRoot, 'dist');
  if (!fs.existsSync(path.join(distDir, 'index.html'))) {
    throw new Error(`Missing built bundle at ${distDir}; run npm run build first.`);
  }

  // Keep temp path short so Unix domain socket stays well under 104 chars.
  const dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'hc-web-e2e-'));
  const originDir = path.join(dataDir, 'origin.git');
  const projectDir = path.join(dataDir, 'demo-proj');
  fs.mkdirSync(originDir, { recursive: true });
  fs.mkdirSync(projectDir, { recursive: true });
  fs.writeFileSync(path.join(projectDir, 'README.md'), '# HoneyComb Demo Project\n');
  execFileSync('git', ['init', '--bare', originDir], { stdio: 'pipe' });
  execFileSync('git', ['init', '-b', 'main'], { cwd: projectDir, stdio: 'pipe' });
  execFileSync('git', ['config', 'user.name', 'Test'], { cwd: projectDir, stdio: 'pipe' });
  execFileSync('git', ['config', 'user.email', 'test@example.com'], { cwd: projectDir, stdio: 'pipe' });
  execFileSync('git', ['add', 'README.md'], { cwd: projectDir, stdio: 'pipe' });
  execFileSync('git', ['commit', '-m', 'init'], { cwd: projectDir, stdio: 'pipe' });
  execFileSync('git', ['remote', 'add', 'origin', originDir], { cwd: projectDir, stdio: 'pipe' });
  execFileSync('git', ['push', '-u', 'origin', 'main'], { cwd: projectDir, stdio: 'pipe' });
  const baseCommit = execFileSync('git', ['rev-parse', 'HEAD'], {
    cwd: projectDir,
    encoding: 'utf8',
  }).trim();

  const binaryPath = path.join(dataDir, 'honeycombd');
  execFileSync(
    'go',
    ['build', '-o', binaryPath, './honeycomb/cmd/honeycombd'],
    {
      cwd: repoRoot,
      env: { ...process.env, CGO_ENABLED: '0' },
      stdio: 'pipe',
    },
  );

  const port = await getFreePort();
  const addr = `127.0.0.1:${port}`;
  const baseURL = `http://${addr}`;
  const socketPath = path.join(dataDir, 'honeycombd.sock');

  const stderrLines: string[] = [];

  function spawnDaemon(): ChildProcess {
    const proc = spawn(
      binaryPath,
      [
        '-addr',
        addr,
        '-web-dir',
        distDir,
        '-data-dir',
        dataDir,
        '-socket',
        socketPath,
        '-agent',
        'none',
        '-credential-key',
        'file',
      ],
      {
        cwd: repoRoot,
        env: { ...process.env },
        stdio: ['ignore', 'pipe', 'pipe'],
      },
    );
    proc.stderr?.on('data', (chunk: Buffer) => {
      stderrLines.push(chunk.toString('utf8'));
    });
    return proc;
  }

  async function stopChild(proc: ChildProcess): Promise<void> {
    if (proc.exitCode !== null || proc.killed) return;
    proc.kill('SIGTERM');
    await new Promise<void>((resolve) => {
      const timer = setTimeout(() => {
        proc.kill('SIGKILL');
        resolve();
      }, 4000);
      proc.once('exit', () => {
        clearTimeout(timer);
        resolve();
      });
    });
  }

  let child: ChildProcess = spawnDaemon();

  try {
    await waitForHealth(baseURL);
  } catch (err) {
    await stopChild(child);
    throw new Error(
      `${String(err)}\nhoneycombd stderr:\n${stderrLines.join('')}`,
    );
  }

  const localRPC = <T = unknown>(method: string, params?: unknown) =>
    callUnixRPC<T>(socketPath, method, params);

  async function restart(): Promise<void> {
    await stopChild(child);
    child = spawnDaemon();
    try {
      await waitForHealth(baseURL);
    } catch (err) {
      await stopChild(child);
      throw new Error(
        `restart failed: ${String(err)}\nhoneycombd stderr:\n${stderrLines.join('')}`,
      );
    }
  }

  async function close(): Promise<void> {
    await stopChild(child);
    fs.rmSync(dataDir, { recursive: true, force: true });
  }

  return {
    baseURL,
    socketPath,
    dataDir,
    projectDir,
    baseCommit,
    localRPC,
    restart,
    close,
  };
}
