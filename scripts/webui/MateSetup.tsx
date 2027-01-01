// mate's own: adding a Project (docs/plans/app-design.md, 4.3), and how the
// page asks for that and the steps before it (MateOnboard.tsx). It asks
// mate's server (internal/webapp/setup.go) for a step and looks at how it
// goes, so a step outlives the page that asked for it.
import { ThreadId } from "@t3tools/contracts/baseSchemas";
import { useNavigate } from "@tanstack/react-router";
import { CheckIcon, FolderIcon, PlusIcon } from "lucide-react";
import { type ReactNode, useEffect, useId, useState } from "react";

import { cn } from "~/lib/utils";
import { usePrimaryEnvironmentId } from "~/state/environments";
import { useVisibleThreadShells } from "~/state/entities";

import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import { Dialog, DialogHeader, DialogPanel, DialogPopup, DialogTitle } from "./ui/dialog";
import { Input } from "./ui/input";
import { Radio, RadioGroup } from "./ui/radio-group";
import { Spinner } from "./ui/spinner";
import { toastManager } from "./ui/toast";

type Adding = {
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

/** Reads how the setup stands, or has mate do a step of it. */
export async function askSetup(step?: { readonly do: string } & Record<string, string>) {
  const answer = await fetch(
    ENDPOINT,
    step && {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(step),
    },
  );
  const said = (await answer.json()) as Setup & { readonly error?: string };
  if (!answer.ok) throw new Error(said.error ?? answer.statusText);
  return said as Setup;
}

/** What went wrong, as a sentence. */
export function sentence(cause: unknown) {
  const text = cause instanceof TypeError ? "mate không trả lời" : cause instanceof Error ? cause.message : String(cause);
  return text.charAt(0).toUpperCase() + text.slice(1) + (/[.!?…”"]$/.test(text) ? "" : ".");
}

/** A Project's name made of a folder's or a repo's: a-z, 0-9 and -. */
function projectName(from: string) {
  const last = from.replace(/[/\s]+$/, "").split("/").at(-1) ?? "";
  return last
    .replace(/\.git$/, "")
    .normalize("NFD")
    .replace(/\p{M}/gu, "")
    .toLowerCase()
    .replaceAll("đ", "d")
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^[0-9-]+/, "")
    .slice(0, 32)
    .replace(/-+$/, "");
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

type From = "folder" | "none";

/**
 * The form that adds a Project. It stays until the Project is there and its
 * Mate was asked to start, then calls onAdded.
 */
export function AddProjectForm({
  onAdded,
  onBusy,
  leave,
}: {
  readonly onAdded: (project: string) => void;
  readonly onBusy?: (busy: boolean) => void;
  /** The button that goes back, shown while nothing runs. */
  readonly leave: ReactNode;
}) {
  const [setup, setSetup] = useState<Setup | null>(null);
  const [from, setFrom] = useState<From>("folder");
  const [path, setPath] = useState("");
  const [typedName, setTypedName] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  // The one this form asked for, or found being added.
  const [watching, setWatching] = useState(false);
  const nameId = useId();

  const name = typedName ?? (from === "folder" ? projectName(path) : "");
  const adding = watching ? setup?.adding : undefined;

  useEffect(() => {
    askSetup().then(
      (now) => {
        setSetup(now);
        if (now.adding && !now.adding.done) setWatching(true);
        if (!now.can) setError("Trang này chỉ để xem.");
      },
      (cause) => setError(sentence(cause)),
    );
  }, []);

  useEffect(() => {
    if (!watching) return;
    if (adding?.done) {
      if (adding.error !== undefined && !adding.added) {
        setWatching(false);
        setError(sentence(new Error(adding.error)));
        return;
      }
      if (adding.error !== undefined) {
        toastManager.add({
          type: "error",
          title: "Đã thêm dự án, nhưng Mate chưa chạy",
          description: sentence(new Error(adding.error)),
        });
      }
      onAdded(adding.project);
      return;
    }
    const timer = setTimeout(() => {
      askSetup().then(setSetup, () => setSetup((now) => now && { ...now })); // asks again
    }, 600);
    return () => clearTimeout(timer);
  }, [adding, onAdded, setup, watching]);

  const add = async () => {
    setError(null);
    try {
      setSetup(await askSetup({ do: "add", from, name, path: from === "folder" ? path : "" }));
      setWatching(true);
    } catch (cause) {
      setError(sentence(cause));
    }
  };

  useEffect(() => onBusy?.(watching), [onBusy, watching]);

  const ready = setup?.can === true && name !== "" && (from !== "folder" || path.trim() !== "");
  return (
    <form
      className="flex flex-col gap-5"
      onSubmit={(event) => {
        event.preventDefault();
        if (ready && !watching) void add();
      }}
    >
      {adding ? (
        <Progress adding={adding} />
      ) : (
        <div className="flex flex-col gap-4">
          <RadioGroup
            aria-label="Mã nguồn đang ở đâu?"
            value={from}
            onValueChange={(value) => {
              setFrom(value as From);
              setError(null);
            }}
            className="gap-2"
          >
            <Choice
              value="folder"
              chosen={from}
              title="Từ thư mục trên máy"
              about={`mate chép một bản vào ${setup?.workspace.path ?? "thư mục làm việc"}, thư mục gốc giữ nguyên`}
            >
              <FolderField
                label="Chọn thư mục mã nguồn"
                value={path}
                onChange={setPath}
                placeholder="~/code/shop"
              />
            </Choice>
            <Choice
              value="none"
              chosen={from}
              title="Dự án mới, chưa có mã nguồn"
              about="Mate lo phần tạo repo khi bạn giao việc đầu tiên"
            />
          </RadioGroup>
          <div className="flex flex-col gap-1.5">
            <label htmlFor={nameId} className="text-sm font-medium">
              Tên dự án
            </label>
            <Input
              id={nameId}
              value={name}
              maxLength={32}
              placeholder="shop"
              spellCheck={false}
              autoCapitalize="off"
              autoCorrect="off"
              onChange={(event) => setTypedName(event.target.value)}
            />
            <p className="text-xs text-muted-foreground">
              Chữ thường không dấu, số và dấu gạch ngang.
            </p>
          </div>
          {error ? (
            <Alert variant="error" size="compact">
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : null}
        </div>
      )}
      <div className="flex justify-between gap-2">
        {!watching ? (
          <>
            {leave}
            <Button type="submit" disabled={!ready}>
              Thêm dự án
            </Button>
          </>
        ) : adding?.stoppable ? (
          <Button
            type="button"
            variant="ghost"
            onClick={() => void askSetup({ do: "cancel" }).then(setSetup, () => {})}
          >
            Dừng
          </Button>
        ) : null}
      </div>
    </form>
  );
}

function Choice({
  value,
  chosen,
  title,
  about,
  children,
}: {
  readonly value: From;
  readonly chosen: From;
  readonly title: string;
  readonly about: string;
  readonly children?: ReactNode;
}) {
  const on = value === chosen;
  return (
    <div
      className={cn(
        "rounded-xl border transition-colors",
        on ? "border-primary bg-primary/6" : "border-border hover:bg-accent/50",
      )}
    >
      <label className="flex cursor-pointer items-start gap-3 px-3.5 py-3">
        <Radio value={value} className="mt-0.5" />
        <span className="flex min-w-0 flex-col gap-0.5">
          <span className="text-sm font-medium">{title}</span>
          <span className="text-xs text-muted-foreground">{about}</span>
        </span>
      </label>
      {on && children ? <div className="px-3.5 pb-3.5 pl-10.5">{children}</div> : null}
    </div>
  );
}

/** How adding the Project goes, a line for each step. */
function Progress({ adding }: { readonly adding: Adding }) {
  const now = adding.steps.findIndex((step) => !step.done);
  return (
    <ul className="flex flex-col gap-2 py-2 text-sm" aria-live="polite">
      {adding.steps.map((step, index) => (
        <li
          key={step.text}
          className={cn(
            "flex items-center gap-2.5",
            index > now && now >= 0 && "text-muted-foreground",
          )}
        >
          <span className="flex size-4 shrink-0 items-center justify-center">
            {step.done ? (
              <CheckIcon aria-label="Xong" className="size-4 text-success" />
            ) : index === now ? (
              <Spinner className="size-3.5" />
            ) : null}
          </span>
          {step.text}
        </li>
      ))}
    </ul>
  );
}

/** Opens a new Project's Mate once the page's list has it. */
export function useOpenNewMate(onOpen?: () => void) {
  const environmentId = usePrimaryEnvironmentId();
  const navigate = useNavigate();
  const [project, setProject] = useState<string | null>(null);
  const listed = useVisibleThreadShells().some((thread) => thread.id === `mate.${project}`);
  useEffect(() => {
    if (project === null || environmentId === null || !listed) return;
    setProject(null);
    onOpen?.();
    void navigate({
      to: "/$environmentId/$threadId",
      params: { environmentId, threadId: ThreadId.make(`mate.${project}`) },
    });
  }, [environmentId, listed, navigate, onOpen, project]);
  return setProject;
}

/** The + beside "Dự án". */
export function MateAddProject() {
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [close] = useState(() => () => setOpen(false));
  const openMate = useOpenNewMate(close);
  return (
    <>
      <button
        type="button"
        aria-label="Thêm dự án"
        title="Thêm dự án"
        onClick={() => setOpen(true)}
        className="ml-auto flex size-6 cursor-pointer items-center justify-center rounded-md text-sidebar-muted-foreground outline-none hover:bg-sidebar-row-hover hover:text-sidebar-foreground focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring"
      >
        <PlusIcon aria-hidden className="size-3.5" />
      </button>
      <Dialog open={open} onOpenChange={(next) => setOpen(next || busy)}>
        <DialogPopup showCloseButton={!busy}>
          <DialogHeader>
            <DialogTitle>Thêm dự án</DialogTitle>
          </DialogHeader>
          <DialogPanel>
            <AddProjectForm
              onAdded={openMate}
              onBusy={setBusy}
              leave={
                <Button type="button" variant="ghost" onClick={close}>
                  Hủy
                </Button>
              }
            />
          </DialogPanel>
        </DialogPopup>
      </Dialog>
    </>
  );
}
