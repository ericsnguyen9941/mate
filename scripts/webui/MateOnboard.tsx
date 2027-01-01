// mate's own: what somebody new sees instead of the chat, until there is a
// Project (docs/plans/app-design.md, 4.3). First the machine: what mate needs
// on it, and where the Projects go. Then the first Project, which is the form
// the + in the side list opens too.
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
import { type ReactNode, useCallback, useEffect, useState } from "react";

import { T3Wordmark } from "./T3Wordmark";
import {
  AddProjectForm,
  askSetup,
  FolderField,
  folderPicker,
  sentence,
  type Setup,
  type Tool,
} from "./MateSetup";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import { Spinner } from "./ui/spinner";

export function MateOnboard({ onAdded }: { readonly onAdded: (project: string) => void }) {
  const [setup, setSetup] = useState<Setup | null>(null);
  const [error, setError] = useState<string | null>(null);
  // The workspace may be there from an earlier try: then only the Project is left.
  const [step, setStep] = useState<"machine" | "project" | null>(null);

  useEffect(() => {
    askSetup().then(
      (now) => {
        setSetup(now);
        setStep(now.workspace.ready ? "project" : "machine");
      },
      (cause) => setError(sentence(cause)),
    );
  }, []);

  return (
    <main className="fixed inset-0 z-[60] overflow-y-auto bg-background text-foreground">
      <div className="mx-auto flex min-h-full w-full max-w-xl flex-col justify-center gap-6 px-6 py-12">
        {step === "machine" && setup ? (
          <Machine setup={setup} onSetup={setSetup} onNext={() => setStep("project")} />
        ) : step === "project" ? (
          <>
            <Title title="Dự án đầu tiên">Mã nguồn đang ở đâu?</Title>
            <AddProjectForm
              onAdded={onAdded}
              leave={
                <Button type="button" variant="ghost" onClick={() => setStep("machine")}>
                  Quay lại
                </Button>
              }
            />
          </>
        ) : error ? (
          <Problem>{error}</Problem>
        ) : null}
      </div>
    </main>
  );
}

function Title({ title, children }: { readonly title: string; readonly children: ReactNode }) {
  return (
    <header className="flex flex-col gap-2">
      <T3Wordmark aria-hidden className="mb-1 size-7 text-[#e77859]" />
      <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
      <p className="text-sm text-muted-foreground">{children}</p>
    </header>
  );
}

function Problem({ children }: { readonly children: ReactNode }) {
  return (
    <Alert variant="error" size="compact">
      <AlertDescription>{children}</AlertDescription>
    </Alert>
  );
}

function Machine({
  setup,
  onSetup,
  onNext,
}: {
  readonly setup: Setup;
  readonly onSetup: (setup: Setup) => void;
  readonly onNext: () => void;
}) {
  const [busy, setBusy] = useState<"check" | "workspace" | null>(null);
  const [error, setError] = useState<string | null>(null);
  // Another place for the workspace, null for the usual one.
  const [place, setPlace] = useState<string | null>(null);
  const pick = folderPicker("Chọn nơi mate chứa các dự án", setPlace);
  const waiting = setup.signingIn && !setup.signingIn.done ? setup.signingIn : null;

  const ask = useCallback(
    async (step?: Parameters<typeof askSetup>[0]) => {
      setError(null);
      try {
        onSetup(await askSetup(step));
        return true;
      } catch (cause) {
        setError(sentence(cause));
        return false;
      }
    },
    [onSetup],
  );
  const check = useCallback(async () => {
    setBusy("check");
    await ask({ do: "check" });
    setBusy(null);
  }, [ask]);

  const unchecked = setup.tools === null;
  useEffect(() => {
    if (unchecked) void check();
  }, [check, unchecked]);

  // What is missing gets installed somewhere else: look again on coming back.
  const lacks = setup.tools?.some((tool) => tool.state === "missing") === true;
  useEffect(() => {
    if (!lacks) return;
    const look = () => void askSetup({ do: "check" }).then(onSetup, () => {});
    window.addEventListener("focus", look);
    return () => window.removeEventListener("focus", look);
  }, [lacks, onSetup]);

  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => void ask(), 1000);
    return () => clearTimeout(timer);
  }, [ask, setup, waiting]);

  const next = async () => {
    if (setup.workspace.ready) {
      onNext();
      return;
    }
    setBusy("workspace");
    if (await ask({ do: "workspace", path: place ?? "" })) {
      // The page's server now serves that workspace, and the page starts anew on it.
      window.location.replace("/");
      return;
    }
    setBusy(null);
  };

  const stopped = setup.tools?.filter(
    (tool) => tool.required && (tool.state === "missing" || tool.state === "signedout"),
  );
  const problem = error ?? (setup.signingIn?.error && sentence(new Error(setup.signingIn.error)));
  return (
    <>
      <Title title="Bắt đầu với mate">
        Mỗi dự án có một Mate. Bạn giao việc cho Mate, Mate chia cho các Crew làm rồi báo lại kết
        quả.
      </Title>
      <section className="flex flex-col gap-2">
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-medium">Máy này</h2>
          <Button
            size="xs"
            variant="ghost"
            disabled={busy !== null || waiting !== null || !setup.can}
            onClick={() => void check()}
          >
            {busy === "check" ? <Spinner className="size-3" /> : null}
            Kiểm tra lại
          </Button>
        </div>
        <ul className="divide-y rounded-xl border bg-card text-card-foreground">
          {setup.tools?.map((tool) => (
            <ToolRow
              key={tool.id}
              tool={tool}
              waiting={waiting?.tool === tool.id ? (waiting.hint ?? "") : null}
              disabled={!setup.can || (waiting !== null && waiting.tool !== tool.id)}
              onAsk={(step) => void ask(step)}
            />
          )) ?? (
            <li className="flex h-15 items-center gap-3 px-3.5 text-sm text-muted-foreground">
              <Spinner className="size-4" />
              Đang xem máy này có những gì…
            </li>
          )}
        </ul>
      </section>
      <section className="flex flex-col gap-2">
        <h2 className="text-sm font-medium">Thư mục làm việc</h2>
        <div className="flex flex-col gap-3 rounded-xl border bg-card px-3.5 py-3 text-card-foreground">
          <div className="flex items-center gap-3">
            <FolderIcon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
            <span className="flex min-w-0 flex-1 flex-col gap-0.5">
              <span className="truncate text-sm font-medium">{place || setup.workspace.path}</span>
              <span className="text-xs text-muted-foreground">
                {setup.workspace.ready
                  ? "Nơi chứa các dự án"
                  : "mate tạo thư mục này để chứa các dự án"}
              </span>
            </span>
            {setup.workspace.ready || (place !== null && !pick) ? null : (
              <Button size="sm" variant="outline" onClick={pick ?? (() => setPlace(""))}>
                Chọn nơi khác…
              </Button>
            )}
          </div>
          {place === null || pick || setup.workspace.ready ? null : (
            <FolderField
              label="Thư mục làm việc"
              value={place}
              onChange={setPlace}
              placeholder={setup.workspace.path}
            />
          )}
        </div>
      </section>
      {problem ? <Problem>{problem}</Problem> : null}
      {!setup.can ? <Problem>Trang này chỉ để xem.</Problem> : null}
      <div className="flex items-center justify-end gap-3">
        {stopped?.length ? (
          <p className="text-xs text-muted-foreground">
            Cần{" "}
            {stopped
              .map((tool) => `${tool.state === "missing" ? "cài" : "đăng nhập"} ${tool.name}`)
              .join(" và ")}{" "}
            để đi tiếp.
          </p>
        ) : null}
        <Button
          disabled={!setup.can || busy !== null || stopped === undefined || stopped.length > 0}
          onClick={() => void next()}
        >
          {busy === "workspace" ? <Spinner className="size-3.5" /> : null}
          Tiếp tục
        </Button>
      </div>
    </>
  );
}

const ICONS: Record<string, LucideIcon> = { github: GitPullRequestIcon, git: GitBranchIcon };

function ToolRow({
  tool,
  waiting,
  disabled,
  onAsk,
}: {
  readonly tool: Tool;
  /** What the person is to do for the sign-in that runs, null when none does. */
  readonly waiting: string | null;
  readonly disabled: boolean;
  readonly onAsk: (step: NonNullable<Parameters<typeof askSetup>[0]>) => void;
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
