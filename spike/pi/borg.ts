/**
 * Spike adapter for pi: forwards pi's events to `borg hook pi EVENT` and
 * applies the answer. Loaded for one session with `pi -e <this file>`.
 *
 * The stand-in answers with a JSON object:
 *   {"add": text}     text to add to the conversation
 *   {"deny": reason}  refuse the tool call
 */

import { spawnSync } from "node:child_process";
import type { ExtensionAPI } from "@earendil-works/pi-coding-agent";

type Answer = { add?: string; deny?: string };

function borg(event: string, input: unknown): Answer {
	const r = spawnSync("borg", ["hook", "pi", event], {
		input: JSON.stringify(input),
		encoding: "utf8",
		timeout: 10000,
	});
	try {
		return JSON.parse(r.stdout || "{}");
	} catch {
		return {};
	}
}

export default function (pi: ExtensionAPI) {
	const session = (ctx: any) => ({
		session_file: ctx.sessionManager.getSessionFile(),
		cwd: ctx.cwd,
	});

	pi.on("session_start", async (event, ctx) => {
		const a = borg("start", { ...session(ctx), reason: event.reason });
		if (a.add) {
			pi.sendMessage({ customType: "borg", content: a.add, display: true }, { deliverAs: "nextTurn" });
		}
	});

	pi.on("session_compact", async (event, ctx) => {
		const a = borg("start", { ...session(ctx), reason: "compact:" + event.reason });
		if (a.add) {
			pi.sendMessage({ customType: "borg", content: a.add, display: true }, { deliverAs: "nextTurn" });
		}
	});

	pi.on("before_agent_start", async (event, ctx) => {
		const a = borg("prompt", { ...session(ctx), type: event.messageType, prompt: event.prompt });
		if (a.add) {
			return { message: { customType: "borg", content: a.add, display: true } };
		}
	});

	pi.on("tool_call", async (event, ctx) => {
		const a = borg("pretool", { ...session(ctx), tool_name: event.toolName, tool_input: event.input });
		if (a.deny) {
			return { block: true, reason: a.deny };
		}
	});

	pi.on("agent_before_settle", async (event, ctx) => {
		const a = borg("stop", session(ctx));
		if (a.add) {
			return {
				entries: [
					...event.entries,
					{ type: "custom_message", customType: "borg", content: a.add, display: true },
				],
				continue: true,
			};
		}
	});

	pi.on("agent_settled", async (event, ctx) => {
		borg("settled", { ...session(ctx), aborted: event.aborted });
	});
}
