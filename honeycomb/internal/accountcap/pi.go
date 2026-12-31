package accountcap

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// PiMCPExtensionName is the name of the extension HoneyComb writes into its
// cache folder and hands to an isolated Pi with --extension.
//
// Pi runs the file with the TypeScript support it has of its own, so the file
// is an ordinary extension of the Pi of the account: it is read from the cache
// folder of HoneyComb, not from the settings folder of the person's own Pi, and
// it survives the account being pointed at a fresh folder.
const PiMCPExtensionName = "pi-honeycomb-mcp-extension.ts"

// The temp folder each call stages the extension in, and the modes of what is
// written. The folder is a sibling of the extension inside the cache folder, so
// the rename into place stays inside one file system.
const (
	piMCPExtensionDirPrefix  = ".pi-honeycomb-extension-"
	piMCPExtensionDirMode    = 0o700
	piMCPExtensionFileMode   = 0o600
	piMCPExtensionEnvCommand = "HONEYCOMB_CAP_COMMAND"
	piMCPExtensionEnvSocket  = "HONEYCOMB_CAP_SOCKET"
	piMCPExtensionEnvToken   = "HONEYCOMB_CAP_TOKEN"
)

// piMCPExtensionSource is the extension itself: one TypeScript file that starts
// the mcp-cap command of honeycombd, speaks the Model Context Protocol to it
// over stdio, registers the tools the capability broker offers with Pi and
// forwards every call back to the broker.
//
// It reads the socket and the token of the session from the environment of the
// process that started Pi, so neither is ever written into a file: the cache
// folder holds the program, never the key. A Pi session that was not given them
// loads the file, finds no command and returns without touching anything.
const piMCPExtensionSource = `/**
 * HoneyComb capability bridge for Pi.
 *
 * An isolated Pi session of HoneyComb runs with the settings folder of its
 * account and without the MCP servers that the configuration of the person's
 * own Pi names. This extension is the one server such a session reaches: it
 * starts the capability broker that honeycombd carries as its "mcp-cap"
 * command, speaks the Model Context Protocol to it over stdio, registers the
 * tools the broker offers with Pi, and sends every call back through the
 * broker, which is where the policy of the session is enforced.
 *
 * The process that starts Pi names three things:
 *
 *   HONEYCOMB_CAP_COMMAND  the honeycombd program that carries mcp-cap
 *   HONEYCOMB_CAP_SOCKET   the socket honeycombd listens on
 *   HONEYCOMB_CAP_TOKEN    the token of this session
 *
 * Without them, or when the broker does not answer, the session is left exactly
 * as it was: nothing is registered, nothing is shown, nothing is thrown. The
 * file imports nothing but Node.js, so the Pi of an account needs nothing
 * installed to run it.
 */
import { spawn } from "node:child_process";

type JsonRpcError = { code?: number; message?: string };

type JsonRpcMessage = {
	jsonrpc?: string;
	id?: number | string;
	method?: string;
	params?: unknown;
	result?: unknown;
	error?: JsonRpcError;
};

type BrokerProcess = ReturnType<typeof spawn>;

type Waiter = { resolve: (value: unknown) => void; reject: (error: Error) => void };

type McpContentBlock = { type?: string; text?: string };

type McpToolResult = { content?: McpContentBlock[]; isError?: boolean };

type McpTool = {
	name: string;
	description?: string;
	inputSchema?: Record<string, unknown>;
};

type McpToolList = { tools?: McpTool[] };

type PiToolContent = { type: "text"; text: string };

type PiToolResult = { content: PiToolContent[]; isError?: boolean };

type PiTool = {
	name: string;
	label: string;
	description: string;
	parameters: Record<string, unknown>;
	execute: (
		toolCallId: string,
		params: Record<string, unknown>,
		signal?: AbortSignal,
	) => Promise<PiToolResult>;
};

type PiApi = {
	registerTool(tool: PiTool): void;
	on(event: string, handler: (...args: unknown[]) => unknown): void;
};

/**
 * CapBrokerClient is one running honeycombd mcp-cap and the JSON-RPC exchange
 * of the Model Context Protocol with it: one message per line, requests
 * answered by id, notifications without one.
 */
class CapBrokerClient {
	private child: BrokerProcess | undefined;
	private nextID = 1;
	private waiters = new Map<number, Waiter>();
	private buffer = "";
	private closed = false;

	constructor(
		private readonly command: string,
		private readonly env: Record<string, string | undefined>,
	) {}

	start(): void {
		const child = spawn(this.command, ["mcp-cap"], {
			env: this.env,
			stdio: ["pipe", "pipe", "pipe"],
		});
		this.child = child;
		child.stdout?.setEncoding("utf8");
		child.stdout?.on("data", (chunk: string) => this.read(chunk));
		child.stderr?.setEncoding("utf8");
		// The broker writes its own log; a reader that is not there would block it.
		child.stderr?.on("data", () => {});
		child.on("error", (error: Error) => this.fail(error));
		child.on("exit", () => this.fail(new Error("honeycombd mcp-cap stopped")));
	}

	request(method: string, params?: unknown): Promise<unknown> {
		if (this.closed) return Promise.reject(new Error("honeycombd mcp-cap is not running"));
		const id = this.nextID++;
		return new Promise<unknown>((resolve, reject) => {
			this.waiters.set(id, { resolve, reject });
			this.write({ jsonrpc: "2.0", id, method, params });
		});
	}

	notify(method: string, params?: unknown): void {
		this.write({ jsonrpc: "2.0", method, params });
	}

	stop(): void {
		const child = this.child;
		this.child = undefined;
		this.fail(new Error("the Pi session ended"));
		child?.kill();
	}

	private write(message: JsonRpcMessage): void {
		const stdin = this.child?.stdin;
		if (!stdin || stdin.destroyed) return;
		stdin.write(JSON.stringify(message) + "\n");
	}

	private fail(error: Error): void {
		if (this.closed) return;
		this.closed = true;
		for (const waiter of this.waiters.values()) waiter.reject(error);
		this.waiters.clear();
	}

	private read(chunk: string): void {
		this.buffer += chunk;
		for (;;) {
			const end = this.buffer.indexOf("\n");
			if (end < 0) return;
			const line = this.buffer.slice(0, end).trim();
			this.buffer = this.buffer.slice(end + 1);
			if (line === "") continue;
			let message: JsonRpcMessage;
			try {
				message = JSON.parse(line) as JsonRpcMessage;
			} catch {
				continue;
			}
			this.dispatch(message);
		}
	}

	private dispatch(message: JsonRpcMessage): void {
		if (message.id !== undefined && message.method !== undefined) {
			// A request from the broker to this client. This bridge answers none.
			this.write({
				jsonrpc: "2.0",
				id: message.id,
				error: { code: -32601, message: "not supported by the HoneyComb Pi extension" },
			});
			return;
		}
		if (message.id === undefined || typeof message.id !== "number") return;
		const waiter = this.waiters.get(message.id);
		if (!waiter) return;
		this.waiters.delete(message.id);
		if (message.error) {
			waiter.reject(new Error(message.error.message ?? "the capability broker refused the call"));
			return;
		}
		waiter.resolve(message.result);
	}
}

function toPiResult(result: McpToolResult | undefined): PiToolResult {
	const blocks = result?.content ?? [];
	const text = blocks
		.map((block) => (block.type === "text" && typeof block.text === "string" ? block.text : JSON.stringify(block)))
		.join("\n");
	return {
		content: [{ type: "text", text: text === "" ? "(no output)" : text }],
		isError: result?.isError === true,
	};
}

function describeError(error: unknown): string {
	if (error instanceof Error) return error.message;
	return String(error);
}

export default function honeycombCapExtension(pi: PiApi): void {
	const command = process.env.HONEYCOMB_CAP_COMMAND ?? "";
	if (command === "") return;

	const env: Record<string, string | undefined> = { ...process.env };
	const socket = process.env.HONEYCOMB_CAP_SOCKET ?? "";
	const token = process.env.HONEYCOMB_CAP_TOKEN ?? "";
	if (socket !== "") env.HONEYCOMB_CAP_SOCKET = socket;
	if (token !== "") env.HONEYCOMB_CAP_TOKEN = token;

	let client: CapBrokerClient | undefined;
	let connecting: Promise<void> | undefined;
	const registered = new Set<string>();

	const connect = async (): Promise<CapBrokerClient> => {
		const next = new CapBrokerClient(command, env);
		next.start();
		try {
			await next.request("initialize", {
				protocolVersion: "2025-06-18",
				capabilities: {},
				clientInfo: { name: "pi-honeycomb-extension", version: "1.0.0" },
			});
			next.notify("notifications/initialized", {});
		} catch (error) {
			next.stop();
			throw error;
		}
		return next;
	};

	const callTool = async (
		name: string,
		params: Record<string, unknown> | undefined,
		signal?: AbortSignal,
	): Promise<PiToolResult> => {
		const active = client;
		if (!active) {
			return {
				content: [{ type: "text", text: "the HoneyComb capability broker is not connected" }],
				isError: true,
			};
		}
		if (signal?.aborted) {
			return { content: [{ type: "text", text: "the tool call was cancelled" }], isError: true };
		}
		try {
			const result = (await active.request("tools/call", {
				name,
				arguments: params ?? {},
			})) as McpToolResult | undefined;
			return toPiResult(result);
		} catch (error) {
			return { content: [{ type: "text", text: describeError(error) }], isError: true };
		}
	};

	const register = async (active: CapBrokerClient): Promise<void> => {
		const listed = (await active.request("tools/list", {})) as McpToolList | undefined;
		for (const tool of listed?.tools ?? []) {
			if (registered.has(tool.name)) continue;
			registered.add(tool.name);
			pi.registerTool({
				name: tool.name,
				label: tool.name,
				description: tool.description ?? "HoneyComb capability broker tool",
				parameters: tool.inputSchema ?? { type: "object", properties: {} },
				execute: (toolCallId, params, signal) => callTool(tool.name, params, signal),
			});
		}
	};

	pi.on("session_start", async () => {
		if (client) return;
		if (!connecting) {
			connecting = (async () => {
				try {
					const active = await connect();
					client = active;
					await register(active);
				} catch {
					// A broker that is not there leaves the session as it was: it runs
					// with the tools it has and nothing of this extension.
					client?.stop();
					client = undefined;
				} finally {
					connecting = undefined;
				}
			})();
		}
		await connecting;
	});

	pi.on("session_shutdown", () => {
		client?.stop();
		client = undefined;
		registered.clear();
	});
}
`

// MaterializePiMCPExtension writes the Pi extension into cacheDir and returns
// the path to hand to Pi with --extension.
//
// A file that already holds the extension is left alone and its path returned,
// so repeated calls cost one read. A file that is missing or holds something
// else is replaced through a temp folder of its own below cacheDir and a rename
// into place: several isolated Pi sessions that start at the same moment each
// write a whole file and the rename gives the name either one of them, never
// half of one. The temp folder is removed before returning.
func MaterializePiMCPExtension(cacheDir string) (string, error) {
	if strings.TrimSpace(cacheDir) == "" {
		return "", errors.New("accountcap: pi extension cache folder is empty")
	}
	source := []byte(piMCPExtensionSource)
	target := filepath.Join(cacheDir, PiMCPExtensionName)
	if current, err := os.ReadFile(target); err == nil && bytes.Equal(current, source) {
		return target, nil
	}
	if err := os.MkdirAll(cacheDir, piMCPExtensionDirMode); err != nil {
		return "", fmt.Errorf("accountcap: create pi extension cache: %w", err)
	}
	dir, err := os.MkdirTemp(cacheDir, piMCPExtensionDirPrefix)
	if err != nil {
		return "", fmt.Errorf("accountcap: create pi extension temp folder: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	staged := filepath.Join(dir, PiMCPExtensionName)
	if err := writeSyncedFile(staged, source, piMCPExtensionFileMode); err != nil {
		return "", fmt.Errorf("accountcap: stage pi extension: %w", err)
	}
	if err := moveIntoPlace(staged, target, source); err != nil {
		return "", fmt.Errorf("accountcap: move pi extension into place: %w", err)
	}
	return target, nil
}

// moveIntoPlace gives the name target the bytes of the staged file.
//
// Another writer may put the same file in place between the read above and
// this rename, and on Windows two writers replacing one name at the same
// moment are refused with Access is denied even though both hold the same
// bytes. A name that already holds those bytes is the result this call was
// after, and a rename that was refused for that reason is tried again for a
// moment: the writers are the isolated sessions that started together.
func moveIntoPlace(staged, target string, source []byte) error {
	const tries, pause = 25, 20 * time.Millisecond
	var err error
	for try := 1; try <= tries; try++ {
		if err = os.Rename(staged, target); err == nil {
			return nil
		}
		if current, readErr := os.ReadFile(target); readErr == nil && bytes.Equal(current, source) {
			return nil
		}
		if try == tries {
			break
		}
		time.Sleep(pause)
	}
	return err
}

// WithPiExtensionArgs returns args with the extension at extPath added, and
// with nothing added when it is already named there.
//
// Pi takes more than one --extension, so an argument list that already names
// another extension keeps it and gains this one. A list that names this one,
// as --extension path, as -e path or as --extension=path, is returned as it
// was, which is what makes calling it twice the same as calling it once. The
// arguments of the caller are never changed: the result is a new slice.
func WithPiExtensionArgs(args []string, extPath string) []string {
	out := slices.Clone(args)
	if extPath == "" {
		return out
	}
	for i, arg := range args {
		switch {
		case arg == "--extension" || arg == "-e":
			if i+1 < len(args) && samePath(args[i+1], extPath) {
				return out
			}
		case strings.HasPrefix(arg, "--extension="):
			if samePath(strings.TrimPrefix(arg, "--extension="), extPath) {
				return out
			}
		case strings.HasPrefix(arg, "-e="):
			if samePath(strings.TrimPrefix(arg, "-e="), extPath) {
				return out
			}
		}
	}
	return append(out, "--extension", extPath)
}

// samePath reports whether two arguments name the same file, as far as a path
// can be compared without asking the file system.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// writeSyncedFile writes content to a new file and syncs it, so the bytes are
// on disk before the name of the file is moved anywhere.
func writeSyncedFile(path string, content []byte, mode os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}
