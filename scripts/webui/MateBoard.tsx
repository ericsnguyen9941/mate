// A Project's board, in place of the chat (docs/plans/app-design.md, 4.2):
// what its Mate asks, what is going on and what is done. The words are the
// Mate's own, from internal/webapp/work.go. The chat stays mounted under it,
// as under T3 Code's Settings, so a half-typed message and the place in the
// talk are there on the way back.
import {
  parseScopedThreadKey,
  scopedThreadKey,
  scopeThreadRef,
} from "@t3tools/client-runtime/environment";
import { ThreadId, type EnvironmentId } from "@t3tools/contracts/baseSchemas";
import type { ScopedThreadRef } from "@t3tools/contracts/environment";
import { useNavigate } from "@tanstack/react-router";
import { use, useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { create } from "zustand";

import { cn } from "~/lib/utils";
import { requestWorkspaceFocus, workspaceAreaProps } from "~/lib/workspaceFocus";
import { useProjects } from "~/state/entities";
import { buildThreadRouteParams } from "~/threadRoutes";

import { BackgroundThreadContext, HiddenThreadContext } from "./chat/backgroundThread";
import { ProjectFavicon } from "./ProjectFavicon";
import { Button } from "./ui/button";
import { Checkbox } from "./ui/checkbox";
import { ScrollArea } from "./ui/scroll-area";
import { toastManager } from "./ui/toast";
import {
  WorkspaceBreadcrumb,
  WorkspaceBreadcrumbItem,
  WorkspaceBreadcrumbSeparator,
  WorkspaceBreadcrumbText,
} from "./WorkspaceBreadcrumb";
import { WorkspacePageHeader } from "./WorkspacePageHeader";

type Board = {
  /** The Mate whose Project it is of. */
  readonly mate: ScopedThreadRef;
  /** The key of the thread it covers. */
  readonly over: string;
  /** The Crew that was open, to go back to. */
  readonly back: ScopedThreadRef | null;
};

type Go = (thread: ScopedThreadRef) => unknown;

const useBoard = create<{
  readonly board: Board | null;
  /** The question picked on a board, which the chat asks before the others. */
  readonly first: string | null;
}>(() => ({ board: null, first: null }));

const projectOf = (mate: ScopedThreadRef) => mate.threadId.slice("mate.".length);

const shownOver = (board: Board | null, openKey: string | null) =>
  board !== null && board.over === openKey ? board : null;

/** The key of the Mate whose board covers the open thread, null for none. */
export function useBoardShown(openKey: string | null) {
  const mate = useBoard((state) => shownOver(state.board, openKey)?.mate);
  return mate === undefined ? null : scopedThreadKey(mate);
}

export function closeBoard() {
  useBoard.setState({ board: null });
}

function leave(board: Board, go: Go) {
  closeBoard();
  if (board.back !== null && scopedThreadKey(board.back) !== board.over) go(board.back);
}

/** Shows a Project's board, over its own Crew when that is open, else over its Mate; or takes it away. */
export function toggleBoard(mate: ScopedThreadRef, openKey: string | null, go: Go) {
  const shown = shownOver(useBoard.getState().board, openKey);
  if (shown !== null && scopedThreadKey(shown.mate) === scopedThreadKey(mate)) {
    leave(shown, go);
    return;
  }
  const open = openKey === null ? null : parseScopedThreadKey(openKey);
  const crew = open?.threadId.startsWith("crew.") ? open : null;
  const own =
    crew?.environmentId === mate.environmentId &&
    crew.threadId.startsWith(`crew.${projectOf(mate)}.`);
  const over = own ? crew : mate;
  useBoard.setState({
    board: { mate, over: scopedThreadKey(over), back: crew ?? shown?.back ?? null },
  });
  if (scopedThreadKey(over) !== openKey) go(over);
}

/** The questions of a thread, the one picked on a board first. */
export function usePickedFirst<T extends { readonly requestId: string }>(asks: T[]): T[] {
  const first = useBoard((state) => state.first);
  const picked = asks.find((ask) => ask.requestId === first);
  return picked === undefined || picked === asks[0]
    ? asks
    : [picked, ...asks.filter((ask) => ask !== picked)];
}

/** A chat, and the board over it: hidden, the chat keeps its size, and hears no key. */
export function UnderBoard({
  environmentId,
  threadId,
  children,
}: {
  readonly environmentId: EnvironmentId;
  readonly threadId: ThreadId;
  readonly children: ReactNode;
}) {
  const key = scopedThreadKey(scopeThreadRef(environmentId, threadId));
  const board = useBoard((state) => shownOver(state.board, key));
  const background = use(BackgroundThreadContext);
  const hidden = use(HiddenThreadContext);
  const covered = board !== null;
  return (
    <>
      <BackgroundThreadContext value={background || covered}>
        <HiddenThreadContext value={hidden || covered}>
          <div className={cn("contents", covered && "invisible")} inert={covered}>
            {children}
          </div>
        </HiddenThreadContext>
      </BackgroundThreadContext>
      {covered ? <MateBoard key={scopedThreadKey(board.mate)} board={board} /> : null}
    </>
  );
}

type RowData = {
  readonly id: number;
  readonly title: string;
  readonly last?: string;
  readonly at: string;
};
type Work = {
  /** Whether a row can be ticked off: not on a page that only looks. */
  readonly act: boolean;
  readonly crews: number;
  readonly lastDone: RowData | null;
  readonly asks: readonly RowData[];
  readonly working: readonly RowData[];
  readonly done: readonly RowData[];
};

const ENDPOINT = "/api/mate/work";

async function post(project: string, action: "okay" | "undo" | "ask", id: number) {
  const answer = await fetch(ENDPOINT, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ project, action, id }),
  });
  const { undoMs, error } = (await answer.json()) as { undoMs?: number; error?: string };
  if (error !== undefined) throw new Error(error);
  return { undoMs: undoMs ?? 0 };
}

/** The board as mate's server has it, read again every few seconds. */
function useWork(project: string) {
  const [read, setRead] = useState<{ text: string; work: Work } | "failed" | null>(null);
  const asked = useRef(0);
  const shown = useRef(0);
  const look = useCallback(async () => {
    const turn = ++asked.current;
    const answer = await fetch(`${ENDPOINT}?project=${encodeURIComponent(project)}`);
    const text = await answer.text();
    if (turn < shown.current) return; // one asked later has answered
    shown.current = turn;
    if (!answer.ok) throw new Error(text);
    setRead((was) =>
      was !== null && was !== "failed" && was.text === text
        ? was
        : { text, work: JSON.parse(text) as Work },
    );
  }, [project]);

  useEffect(() => {
    const again = () => {
      if (document.hidden) return;
      look().catch(() => setRead((was) => was ?? "failed"));
    };
    again();
    const timer = setInterval(again, 3000);
    document.addEventListener("visibilitychange", again);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", again);
    };
  }, [look]);

  return { read, look };
}

/** 18/12, and with its year once that is no longer plain. */
function day(at: string) {
  const date = new Date(at);
  const year = Date.now() - date.getTime() > 300 * 24 * 3600 * 1000 ? `/${date.getFullYear()}` : "";
  return `${date.getDate()}/${date.getMonth() + 1}${year}`;
}

const message = (cause: unknown) => (cause instanceof Error ? cause.message : String(cause));

function MateBoard({ board }: { readonly board: Board }) {
  const { mate, back } = board;
  const id = projectOf(mate);
  const project = useProjects().find(
    (one) => one.id === id && one.environmentId === mate.environmentId,
  );
  const navigate = useNavigate();
  const { read, look } = useWork(id);
  const [ticked, setTicked] = useState<readonly number[]>([]);
  const body = useRef<HTMLDivElement>(null);
  const title = project?.title ?? id;

  const go = (thread: ScopedThreadRef) =>
    navigate({ to: "/$environmentId/$threadId", params: buildThreadRouteParams(thread) });

  const answer = async (ask: RowData) => {
    // It may have been put aside in the chat.
    await post(id, "ask", ask.id).catch(() => {});
    useBoard.setState({ board: null, first: `${mate.threadId}.news${ask.id}` });
    if (scopedThreadKey(mate) !== board.over) await go(mate);
    requestWorkspaceFocus({ area: "composer" });
  };

  const undo = async (row: RowData) => {
    try {
      await post(id, "undo", row.id);
      await look();
    } catch (cause) {
      toastManager.add({ type: "error", title: "Chưa hoàn tác được", description: message(cause) });
    }
  };

  const okay = async (row: RowData, place: number) => {
    if (ticked.includes(row.id)) return; // on its way
    setTicked((was) => [...was, row.id]);
    try {
      const { undoMs } = await post(id, "okay", row.id);
      const toast = toastManager.add({
        type: "success",
        title: "Đã bỏ khỏi bảng",
        description: row.title,
        ...(undoMs > 0
          ? {
              // Gone when the undo is, also while it is pointed at.
              timeout: 0,
              actionProps: {
                children: "Hoàn tác",
                onClick: () => {
                  toastManager.close(toast);
                  void undo(row);
                },
              },
            }
          : {}),
      });
      if (undoMs > 0) setTimeout(() => toastManager.close(toast), undoMs);
      await look();
    } catch (cause) {
      toastManager.add({ type: "error", title: "Chưa xong", description: message(cause) });
    }
    flushSync(() => setTicked((was) => was.filter((one) => one !== row.id)));
    // The row took the focus with it: on to the one in its place.
    if (document.activeElement !== document.body) return;
    const ticks = body.current?.querySelectorAll<HTMLElement>("[data-board-tick]");
    ticks?.[Math.min(place, ticks.length - 1)]?.focus({ preventScroll: true });
  };

  return (
    <section
      {...workspaceAreaProps("board", 1, `Bảng trực của ${title}`)}
      className="absolute inset-0 flex min-h-0 flex-col bg-background outline-none"
    >
      <WorkspacePageHeader>
        <WorkspaceBreadcrumb ariaLabel="Đang xem" className="flex-1">
          <WorkspaceBreadcrumbItem className="shrink gap-1.5">
            {project ? <ProjectFavicon project={project} className="size-3.5" /> : null}
            <WorkspaceBreadcrumbText dir="auto">{title}</WorkspaceBreadcrumbText>
          </WorkspaceBreadcrumbItem>
          <WorkspaceBreadcrumbSeparator>
            <WorkspaceBreadcrumbText>/</WorkspaceBreadcrumbText>
          </WorkspaceBreadcrumbSeparator>
          <WorkspaceBreadcrumbItem current>
            <h2 className="min-w-0">
              <WorkspaceBreadcrumbText>Bảng trực</WorkspaceBreadcrumbText>
            </h2>
          </WorkspaceBreadcrumbItem>
        </WorkspaceBreadcrumb>
        <Button
          size="compact"
          variant="outline"
          onClick={() => {
            leave(board, go);
            requestWorkspaceFocus({ area: "composer" });
          }}
        >
          {back === null ? "Về chat" : "Về Crew"}
        </Button>
      </WorkspacePageHeader>
      <ScrollArea className="flex-1" focusRing={false}>
        <div className="chat-composer-lane">
          <div
            ref={body}
            className="mx-auto flex max-w-(--chat-content-max-width) flex-col gap-4.5 pt-4 pb-8 text-sm"
          >
            {read === null ? null : read === "failed" ? (
              <p className="px-1 text-muted-foreground">Chưa đọc được bảng trực. App đang thử lại.</p>
            ) : (
              <>
                <p className="px-1 wrap-anywhere text-foreground/90">{standing(read.work)}</p>
                <List label="Cần trả lời" rows={read.work.asks} asking>
                  {(row) => (
                    <Row key={row.id} row={row} className="min-h-11 gap-4">
                      <Button
                        size="compact"
                        variant="outline"
                        aria-label={`Trả lời: ${row.title}`}
                        onClick={() => void answer(row)}
                      >
                        Trả lời
                      </Button>
                    </Row>
                  )}
                </List>
                <List label="Đang làm" rows={read.work.working} first={6}>
                  {(row) => (
                    <Row key={row.id} row={row} className="min-h-13 gap-4">
                      <Day at={row.at} />
                    </Row>
                  )}
                </List>
                <List label="Đã xong" rows={read.work.done} first={3}>
                  {(row, place) => (
                    <Row
                      key={row.id}
                      row={row}
                      className="min-h-13 gap-3"
                      lead={
                        <Checkbox
                          data-board-tick
                          checked={ticked.includes(row.id)}
                          disabled={!read.work.act}
                          onCheckedChange={() => void okay(row, place)}
                          aria-label={`Đã xem ${row.title}`}
                          title="Đã xem, bỏ khỏi bảng"
                          className="cursor-pointer after:absolute after:-inset-2"
                        />
                      }
                    >
                      <Day at={row.at} />
                    </Row>
                  )}
                </List>
              </>
            )}
          </div>
        </div>
      </ScrollArea>
    </section>
  );
}

/** Where the Project stands, in a line. */
function standing({ crews, lastDone, asks, working, done }: Work) {
  const said = [];
  if (crews > 0) said.push(`${crews} Crew đang mở.`);
  if (lastDone !== null) {
    if (crews === 0) said.push("Không có Crew nào đang chạy.");
    said.push(`Việc xong gần nhất là ${lastDone.title}, ngày ${day(lastDone.at)}.`);
  } else if (asks.length + working.length + done.length === 0) {
    said.push("Mate chưa ghi việc nào.");
  } else if (crews === 0) {
    said.push("Không có Crew nào đang chạy.");
  }
  return said.join(" ");
}

/** One part of the board: its first rows, and the rest when asked for. */
function List({
  label,
  rows,
  first = Infinity,
  asking = false,
  children,
}: {
  readonly label: string;
  readonly rows: readonly RowData[];
  readonly first?: number;
  readonly asking?: boolean;
  readonly children: (row: RowData, place: number) => ReactNode;
}) {
  const [all, setAll] = useState(false);
  const list = useRef<HTMLUListElement>(null);
  if (rows.length === 0) return null;
  const more = all ? 0 : rows.length - first;
  return (
    <section>
      <h3 className="flex h-8 items-center gap-2 px-1 font-semibold">
        {label}
        <span
          className={cn(
            "font-medium tabular-nums",
            asking ? "text-indigo-600 dark:text-indigo-300" : "text-muted-foreground",
          )}
        >
          {rows.length}
        </span>
      </h3>
      <ul ref={list}>{(all ? rows : rows.slice(0, first)).map(children)}</ul>
      {more > 0 ? (
        <div className="border-t border-border/60">
          <button
            type="button"
            onClick={() => {
              flushSync(() => setAll(true));
              // The button is gone: on from the first row it brought.
              (list.current?.children[first] as HTMLElement | undefined)?.focus({
                preventScroll: true,
              });
            }}
            className="h-8.5 cursor-pointer rounded-md px-1 text-[13px] text-muted-foreground outline-none hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:ring-inset"
          >
            Xem thêm {more}
          </button>
        </div>
      ) : null}
    </section>
  );
}

function Row({
  row,
  className,
  lead,
  children,
}: {
  readonly row: RowData;
  readonly className: string;
  readonly lead?: ReactNode;
  readonly children: ReactNode;
}) {
  return (
    <li
      tabIndex={-1}
      className={cn("flex items-center border-t border-border/60 px-1 py-1.5 outline-none", className)}
    >
      {lead}
      <div className="min-w-0 flex-1">
        <p className="truncate font-medium" title={row.title} dir="auto">
          {row.title}
        </p>
        {row.last ? (
          <p className="truncate text-[13px] leading-4.5 text-muted-foreground" title={row.last} dir="auto">
            {row.last}
          </p>
        ) : null}
      </div>
      {children}
    </li>
  );
}

function Day({ at }: { readonly at: string }) {
  return (
    <time
      dateTime={at}
      title={new Date(at).toLocaleString("vi")}
      className="shrink-0 text-xs text-muted-foreground tabular-nums"
    >
      {day(at)}
    </time>
  );
}
