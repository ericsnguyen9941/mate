// mate's own: what the page's setup steps share (docs/plans/app-design.md,
// 4.3). The page asks mate's server (internal/webapp/setup.go) for a step and
// looks at how it goes, so a step outlives the page that asked for it.
// MateOnboard.tsx and MateAddProject.tsx are the steps.
import {
  CheckIcon,
  CircleDashedIcon,
  ExternalLinkIcon,
  FolderIcon,
  GitBranchIcon,
  GitPullRequestIcon,
  type LucideIcon,
  SparkleIcon,
  SquareTerminalIcon,
} from "lucide-react";
import { useEffect } from "react";

import { Button } from "./ui/button";
import { Input } from "./ui/input";
import { Spinner } from "./ui/spinner";

export type Adding = {
  readonly project: string;
  readonly steps: readonly { readonly text: string; readonly done: boolean }[];
  readonly added: boolean;
  readonly done: boolean;
  /** What it is at can still be stopped, and leaves nothing behind. */
  readonly stoppable?: boolean;
  readonly error?: string;
};

/** A program mate needs on this machine, as it was last found. */
export type Tool = {
  readonly id: string;
  readonly name: string;
  readonly why: string;
  readonly required: boolean;
  readonly state: "ready" | "signedout" | "missing" | "unsure";
  readonly says: string;
  readonly account?: string;
  readonly help?: string;
  readonly install?: boolean;
};

export type Setup = {
  readonly can: boolean;
  readonly workspace: { readonly path: string; readonly ready: boolean };
  /** Null before the first check. */
  readonly tools: readonly Tool[] | null;
  readonly signingIn?: {
    readonly tool: string;
    readonly hint?: string;
    readonly done: boolean;
    readonly error?: string;
  };
  readonly adding?: Adding;
};

const ENDPOINT = "/api/mate/setup";

export type Step = { readonly do: string } & Record<string, string>;

/** Reads how the setup stands, or has mate do a step of it. */
export async function askSetup<Answer = Setup>(step?: Step) {
  const answer = await fetch(
    ENDPOINT,
    step && {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(step),
    },
  );
  const said = (await answer.json()) as Answer & { readonly error?: string };
  if (!answer.ok) throw new Error(said.error ?? answer.statusText);
  return said as Answer;
}

/** What went wrong, as a sentence. */
export function sentence(cause: unknown) {
  const text = cause instanceof TypeError ? "mate không trả lời" : cause instanceof Error ? cause.message : String(cause);
  return text.charAt(0).toUpperCase() + text.slice(1) + (/[.!?…”"]$/.test(text) ? "" : ".");
}

type AppBridge = { readonly postMessage: (message: object) => Promise<string | null> };

/** What the Mac app does for its page; a plain browser has none. */
function appBridge() {
  const { webkit } = window as { webkit?: { messageHandlers?: { mate?: AppBridge } } };
  return webkit?.messageHandlers?.mate ?? null;
}

/** Has the Mac app ask for a folder; null in a plain browser, which cannot. */
export function folderPicker(title: string, onPick: (path: string) => void) {
  const app = appBridge();
  return app && (() => void app.postMessage({ ask: "folder", title }).then((path) => path && onPick(path)));
}

/** The same, for T3 Code's composer, which asks its own desktop app. */
export function composerFolderPicker() {
  const app = appBridge();
  return app
    ? (_from?: { readonly initialPath?: string }) => app.postMessage({ ask: "folder", title: "Chọn thư mục gửi kèm lời nhắn" })
    : undefined;
}

/** A folder's path, typed or, in the Mac app, picked. */
export function FolderField({
  label,
  value,
  onChange,
  placeholder,
}: {
  readonly label: string;
  readonly value: string;
  readonly onChange: (path: string) => void;
  readonly placeholder: string;
}) {
  const pick = folderPicker(label, onChange);
  return (
    <div className="flex items-center gap-2">
      <Input
        aria-label={label}
        value={value}
        placeholder={placeholder}
        spellCheck={false}
        autoCapitalize="off"
        autoCorrect="off"
        onChange={(event) => onChange(event.target.value)}
      />
      {pick ? (
        <Button type="button" variant="outline" onClick={pick}>
          <FolderIcon />
          Chọn…
        </Button>
      ) : null}
    </div>
  );
}

/** The sign-in that waits for the person, looked at until it is over. */
export function useSigningIn(setup: Setup | null, onSetup: (setup: Setup) => void) {
  const waiting = setup?.signingIn && !setup.signingIn.done ? setup.signingIn : null;
  useEffect(() => {
    if (!setup || !waiting) return;
    const timer = setTimeout(() => {
      askSetup().then(onSetup, () => onSetup({ ...setup })); // asks again
    }, 1000);
    return () => clearTimeout(timer);
  }, [onSetup, setup, waiting]);
  return waiting;
}

const ICONS: Record<string, LucideIcon> = { github: GitPullRequestIcon, git: GitBranchIcon };

/** One line of the machine check. */
export function ToolRow({
  tool,
  waiting,
  disabled,
  onAsk,
}: {
  readonly tool: Tool;
  /** What the person is to do for the sign-in that runs, null when none does. */
  readonly waiting: string | null;
  readonly disabled: boolean;
  readonly onAsk: (step: Step) => void;
}) {
  const Icon = ICONS[tool.id] ?? (tool.required ? SparkleIcon : SquareTerminalIcon);
  return (
    <li className="flex min-h-15 items-center gap-3 px-3.5 py-2.5">
      <Icon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
        <span className="text-sm font-medium">{tool.name}</span>
        <span className="text-xs text-muted-foreground" aria-live="polite">
          {waiting || tool.why}
        </span>
      </span>
      {waiting !== null ? (
        <>
          <Spinner className="size-3.5" />
          <Button size="sm" variant="ghost" onClick={() => onAsk({ do: "stop-signin" })}>
            Hủy
          </Button>
        </>
      ) : tool.state === "ready" ? (
        <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <CheckIcon aria-hidden className="size-4 text-success" />
          {tool.says}
        </span>
      ) : tool.state === "signedout" ? (
        <Button
          size="sm"
          variant="outline"
          disabled={disabled}
          aria-label={`Đăng nhập ${tool.name}`}
          onClick={() => onAsk({ do: "signin", tool: tool.id })}
        >
          Đăng nhập
        </Button>
      ) : tool.state === "missing" ? (
        <>
          <span className="text-xs text-muted-foreground">{tool.says}</span>
          {tool.install ? (
            <Button
              size="sm"
              variant="outline"
              disabled={disabled}
              onClick={() => onAsk({ do: "install" })}
            >
              Cài đặt…
            </Button>
          ) : (
            <Button
              size="sm"
              variant="outline"
              render={<a href={tool.help} target="_blank" rel="noreferrer" />}
            >
              Cách cài
              <ExternalLinkIcon />
            </Button>
          )}
        </>
      ) : (
        <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <CircleDashedIcon aria-hidden className="size-4" />
          {tool.says}
        </span>
      )}
    </li>
  );
}
