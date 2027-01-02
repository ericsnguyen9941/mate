// mate's own: adding a Project (docs/plans/app-design.md, 4.3), the first one
// in MateOnboard.tsx and later ones from the + in the side list.
import { ThreadId } from "@t3tools/contracts/baseSchemas";
import { useNavigate } from "@tanstack/react-router";
import { CheckIcon, LockIcon, PlusIcon } from "lucide-react";
import { type ReactNode, useCallback, useEffect, useId, useState } from "react";

import { cn } from "~/lib/utils";
import { usePrimaryEnvironmentId } from "~/state/environments";
import { useVisibleThreadShells } from "~/state/entities";

import {
  type Adding,
  askSetup,
  FolderField,
  sentence,
  type Setup,
  ToolRow,
  useSigningIn,
} from "./MateSetup";
import { Alert, AlertDescription } from "./ui/alert";
import { Button } from "./ui/button";
import { Dialog, DialogHeader, DialogPanel, DialogPopup, DialogTitle } from "./ui/dialog";
import { Input } from "./ui/input";
import { Radio, RadioGroup } from "./ui/radio-group";
import { Spinner } from "./ui/spinner";
import { toastManager } from "./ui/toast";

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

type Repo = {
  /** owner/name */
  readonly name: string;
  readonly about?: string;
  readonly private: boolean;
  readonly pushedAt: string;
};

/** The owner/name in a link to a repo on GitHub, or typed as such. */
function repoIn(text: string) {
  const said = text.trim();
  const link = /^(?:(?:https?:\/\/)?(?:www\.)?github\.com\/|git@github\.com:)([^/\s]+\/[^/\s?#]+)/.exec(said);
  const name = (link?.[1] ?? said).replace(/\.git$/, "");
  return /^[A-Za-z0-9-]+\/[A-Za-z0-9._-]+$/.test(name) ? name : null;
}

const agoWords = new Intl.RelativeTimeFormat("vi", { numeric: "auto" });

/** How long ago, to the day: "hôm qua", "3 tháng trước". */
function ago(at: string) {
  const days = Math.round((Date.now() - Date.parse(at)) / 86_400_000);
  if (!(days >= 0 && days < 20_000)) return "chưa có gì"; // no push yet is the year 1
  if (days < 30) return agoWords.format(-days, "day");
  if (days < 365) return agoWords.format(-Math.round(days / 30), "month");
  return agoWords.format(-Math.round(days / 365), "year");
}

/** The account's repos, found by name, or any other one by its link. */
function RepoField({
  value,
  onChange,
  onFail,
}: {
  readonly value: string;
  readonly onChange: (repo: string) => void;
  readonly onFail: () => void;
}) {
  const [repos, setRepos] = useState<readonly Repo[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  // After a try that failed the form is new: what was picked shows again.
  const [query, setQuery] = useState(value);

  const load = useCallback(() => {
    setError(null);
    askSetup<{ readonly repos: readonly Repo[] }>({ do: "repos" }).then(
      (answer) => setRepos(answer.repos),
      (cause) => {
        setError(sentence(cause));
        onFail();
      },
    );
  }, [onFail]);
  useEffect(load, [load]);

  const words = query.trim().toLowerCase();
  const linked = repoIn(query);
  const found = (repos ?? []).filter(
    (repo) =>
      repo.name.toLowerCase().includes(linked?.toLowerCase() ?? words) ||
      repo.about?.toLowerCase().includes(words),
  );
  const other =
    linked !== null && !found.some((repo) => repo.name.toLowerCase() === linked.toLowerCase())
      ? linked
      : null;
  return (
    <div className="flex flex-col gap-2">
      <Input
        aria-label="Tìm repo, hoặc dán link"
        placeholder="Tìm repo, hoặc dán link"
        value={query}
        spellCheck={false}
        autoCapitalize="off"
        autoCorrect="off"
        onChange={(event) => setQuery(event.target.value)}
        onKeyDown={(event) => {
          const first = other ?? found[0]?.name;
          if (event.key !== "Enter" || event.nativeEvent.isComposing) return;
          event.preventDefault(); // it picks, and does not send the form
          if (first) onChange(first);
        }}
      />
      {error ? (
        <div className="flex items-center gap-3">
          <p className="min-w-0 flex-1 text-xs text-destructive-foreground">{error}</p>
          <Button type="button" size="sm" variant="outline" onClick={load}>
            Thử lại
          </Button>
        </div>
      ) : null}
      {repos === null && error === null ? (
        <p className="flex items-center gap-2 py-1 text-xs text-muted-foreground">
          <Spinner className="size-3.5" />
          Đang lấy danh sách repo…
        </p>
      ) : null}
      {repos !== null && found.length === 0 && other === null ? (
        <p className="py-1 text-xs text-muted-foreground">
          {repos.length === 0 ? "Tài khoản này chưa có repo nào." : "Không có repo nào khớp."} Repo
          của người khác hoặc của tổ chức thì dán link vào ô trên.
        </p>
      ) : null}
      {found.length > 0 || other !== null ? (
        <ul className="max-h-52 overflow-y-auto rounded-lg border bg-background">
          {other !== null ? (
            <RepoRow
              name={other}
              about="Tải repo này"
              on={value === other}
              onPick={() => onChange(other)}
            />
          ) : null}
          {found.map((repo) => (
            <RepoRow
              key={repo.name}
              name={repo.name}
              about={ago(repo.pushedAt)}
              secret={repo.private}
              on={value === repo.name}
              onPick={() => onChange(repo.name)}
            />
          ))}
        </ul>
      ) : null}
    </div>
  );
}

function RepoRow({
  name,
  about,
  secret = false,
  on,
  onPick,
}: {
  readonly name: string;
  readonly about: string;
  readonly secret?: boolean;
  readonly on: boolean;
  readonly onPick: () => void;
}) {
  return (
    <li className="border-b last:border-b-0">
      <button
        type="button"
        aria-pressed={on}
        onClick={onPick}
        className={cn(
          "flex h-9 w-full cursor-pointer items-center gap-2 px-3 text-left text-sm outline-none hover:bg-accent focus-visible:bg-accent",
          on && "bg-accent",
        )}
      >
        <span className="min-w-0 truncate">{name}</span>
        {secret ? (
          <LockIcon aria-label="Riêng tư" className="size-3 shrink-0 text-muted-foreground" />
        ) : null}
        <span className="ml-auto shrink-0 text-xs text-muted-foreground">{about}</span>
        <CheckIcon aria-hidden className={cn("size-4 shrink-0", !on && "invisible")} />
      </button>
    </li>
  );
}

type From = "github" | "folder" | "none";

/**
 * The form that adds a Project. It stays until the Project is there and its
 * Mate was asked to start, then calls onAdded.
 */
export function AddProjectForm({
  onAdded,
  onBusy,
  leave,
  signIn = false,
}: {
  readonly onAdded: (project: string) => void;
  readonly onBusy?: (busy: boolean) => void;
  /** The button that goes back, shown while nothing runs. */
  readonly leave: ReactNode;
  /** Offers to sign in to GitHub where that is missing. */
  readonly signIn?: boolean;
}) {
  const [setup, setSetup] = useState<Setup | null>(null);
  const [picked, setPicked] = useState<From | null>(null);
  const [repo, setRepo] = useState("");
  const [path, setPath] = useState("");
  const [typedName, setTypedName] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  // The one this form asked for, or found being added.
  const [watching, setWatching] = useState(false);
  const nameId = useId();

  const github = setup?.tools?.find((tool) => tool.id === "github");
  const hasGitHub = github?.state === "ready" || github?.state === "unsure";
  const from = picked === "github" || picked === null ? (hasGitHub ? "github" : "folder") : picked;
  const source = { github: repo, folder: path, none: "" }[from];
  const name = typedName ?? projectName(source);
  const waiting = useSigningIn(setup, setSetup);
  const adding = watching ? setup?.adding : undefined;

  const check = useCallback(() => void askSetup({ do: "check" }).then(setSetup, () => {}), []);
  const ask = (step: Parameters<typeof askSetup>[0]) => {
    setError(null);
    askSetup(step).then(setSetup, (cause) => setError(sentence(cause)));
  };

  useEffect(() => {
    askSetup().then(
      (now) => {
        setSetup(now);
        if (now.adding && !now.adding.done) setWatching(true);
        if (!now.can) setError("Trang này chỉ để xem.");
        else if (now.tools === null) check();
      },
      (cause) => setError(sentence(cause)),
    );
  }, [check]);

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
      setSetup(await askSetup({ do: "add", from, name, path, repo }));
      setWatching(true);
    } catch (cause) {
      setError(sentence(cause));
    }
  };

  useEffect(() => onBusy?.(watching), [onBusy, watching]);

  const ready =
    setup?.can === true && name !== "" && (from === "none" || source.trim() !== "");
  const signInError = signIn && setup?.signingIn?.error;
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
              setPicked(value as From);
              setError(null);
            }}
            className="gap-2"
          >
            {hasGitHub ? (
              <Choice
                value="github"
                chosen={from}
                title="Từ GitHub"
                about={
                  github.account
                    ? `Các repo của tài khoản ${github.account}`
                    : "Các repo của tài khoản trên máy này"
                }
              >
                <RepoField value={repo} onChange={setRepo} onFail={check} />
              </Choice>
            ) : setup?.can && setup.tools === null ? (
              <p className="flex h-15 items-center gap-3 rounded-xl border px-3.5 text-xs text-muted-foreground">
                <Spinner className="size-4" />
                Đang xem GitHub trên máy này…
              </p>
            ) : github && signIn ? (
              <ul className="rounded-xl border">
                <ToolRow
                  tool={github}
                  waiting={waiting?.tool === github.id ? (waiting.hint ?? "") : null}
                  disabled={setup?.can !== true}
                  onAsk={ask}
                />
              </ul>
            ) : null}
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
          {error || signInError ? (
            <Alert variant="error" size="compact">
              <AlertDescription>{error || sentence(new Error(signInError || ""))}</AlertDescription>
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
              signIn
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
