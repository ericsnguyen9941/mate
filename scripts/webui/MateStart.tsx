// mate's own, over the composer of a Mate (docs/plans/app-design.md, 4.3): one
// that is off is turned on here, and one nobody has given any work has three
// first jobs to pick from, which go into the composer and no further. mate's
// server (internal/webapp/setup.go) says which it is. A chat that a restart put
// away (internal/webapp/chats.go) has no composer, and says so here.
import { ThreadId } from "@t3tools/contracts/baseSchemas";
import type { ScopedThreadRef } from "@t3tools/contracts/environment";
import { useNavigate } from "@tanstack/react-router";
import { ArchiveIcon, PowerIcon } from "lucide-react";
import { useCallback, useEffect, useState } from "react";

import type { ComposerHandleRef } from "~/composerHandleContext";
import { useComposerDraftStore, useComposerThreadDraft } from "~/composerDraftStore";
import { buildThreadRouteParams } from "~/threadRoutes";

import { endedAt, type OldChat } from "../MateMenu";
import { sentence } from "../MateSetup";
import { Button } from "../ui/button";
import { Spinner } from "../ui/spinner";
import { toastManager } from "../ui/toast";

type Mate = {
  readonly off: boolean;
  readonly can: boolean;
  /** Nobody has written to it yet. */
  readonly fresh: boolean;
  /** Its Project has a repo. */
  readonly source: boolean;
  /** The chat a restart put away, while nothing is said in this one. */
  readonly last?: OldChat;
};

type Job = { readonly title: string; readonly text: string };

const JOBS: readonly Job[] = [
  {
    title: "Giải thích dự án này",
    text: "Giải thích dự án này: nó làm gì, gồm những phần nào và chạy ra sao.",
  },
  { title: "Chạy thử trên máy", text: "Chạy thử dự án này trên máy rồi chỉ cách mở nó." },
  {
    title: "Tìm lỗi nên sửa trước",
    text: "Tìm những lỗi nên sửa trước và nói vì sao. Chưa sửa gì.",
  },
];
/** For a Project with no source yet; the person ends the sentence. */
const FIRST_JOBS: readonly Job[] = [
  { title: "Làm một trang web", text: "Làm một trang web đơn giản về " },
  { title: "Làm một công cụ nhỏ", text: "Làm một công cụ nhỏ để " },
  {
    title: "Bàn ý tưởng trước",
    text: "Hỏi lại những gì còn thiếu rồi đề xuất cách làm ý tưởng này: ",
  },
];

const ENDPOINT = "/api/mate/mate";

type Props = { readonly threadRef: ScopedThreadRef; readonly composerRef: ComposerHandleRef };

/** A chat that was put away is for reading. */
export const isPutAway = (threadId: string) => threadId.includes("@");

export function MateStart({
  threadRef,
  composerRef,
}: Pick<Props, "composerRef"> & { readonly threadRef: ScopedThreadRef | null }) {
  if (threadRef && isPutAway(threadRef.threadId)) return <PutAway threadRef={threadRef} />;
  if (!threadRef?.threadId.startsWith("mate.")) return null;
  return <OfMate key={threadRef.threadId} threadRef={threadRef} composerRef={composerRef} />;
}

const BAR =
  "mb-2 flex items-center gap-3 rounded-xl border bg-card px-3.5 py-2.5 text-sm text-card-foreground";

function useOpenChat({ environmentId }: ScopedThreadRef) {
  const navigate = useNavigate();
  return (threadId: string) =>
    void navigate({
      to: "/$environmentId/$threadId",
      params: buildThreadRouteParams({ environmentId, threadId: ThreadId.make(threadId) }),
    });
}

function PutAway({ threadRef }: Pick<Props, "threadRef">) {
  const open = useOpenChat(threadRef);
  return (
    <div className={BAR}>
      <ArchiveIcon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      <span className="min-w-0 flex-1">Chat đã lưu trữ, chỉ để xem lại.</span>
      <Button size="sm" onClick={() => open(threadRef.threadId.split("@")[0]!)}>
        Về chat đang dùng
      </Button>
    </div>
  );
}

function OfMate({ threadRef, composerRef }: Props) {
  const { threadId } = threadRef;
  const [mate, setMate] = useState<Mate | null>(null);
  const [starting, setStarting] = useState(false);
  const open = useOpenChat(threadRef);

  const refresh = useCallback(async () => {
    const answer = await fetch(`${ENDPOINT}?thread=${encodeURIComponent(threadId)}`);
    if (answer.ok) setMate((await answer.json()) as Mate);
  }, [threadId]);

  useEffect(() => {
    const look = () => {
      if (!document.hidden) refresh().catch(() => {});
    };
    look();
    const timer = setInterval(look, 4000);
    document.addEventListener("visibilitychange", look);
    return () => {
      clearInterval(timer);
      document.removeEventListener("visibilitychange", look);
    };
  }, [refresh]);

  const start = async () => {
    setStarting(true);
    try {
      const answer = await fetch(ENDPOINT, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ thread: threadId }),
      });
      const { error } = (await answer.json()) as { error?: string };
      if (error !== undefined) throw new Error(error);
      await refresh();
    } catch (cause) {
      toastManager.add({ type: "error", title: "Chưa bật được Mate", description: sentence(cause) });
    } finally {
      setStarting(false);
    }
  };

  if (mate && !mate.off && mate.last) {
    const { last } = mate;
    return (
      <div className={BAR}>
        <ArchiveIcon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
        <span className="min-w-0 flex-1">
          Chat cũ tới {endedAt(last)} đã vào lưu trữ.
          <span className="block text-xs text-muted-foreground">
            Mate vẫn nhớ việc cũ, cứ nhắn tiếp như thường.
          </span>
        </span>
        <Button size="sm" variant="outline" onClick={() => open(last.thread)}>
          Xem chat cũ
        </Button>
      </div>
    );
  }
  if (!mate?.off) {
    return mate?.fresh ? (
      <Jobs
        jobs={mate.source ? JOBS : FIRST_JOBS}
        threadRef={threadRef}
        composerRef={composerRef}
      />
    ) : null;
  }
  return (
    <div className={BAR}>
      <PowerIcon aria-hidden className="size-4 shrink-0 text-muted-foreground" />
      <span className="min-w-0 flex-1">
        {starting ? "Đang bật Mate…" : "Mate đang tắt."}
        <span className="block text-xs text-muted-foreground">
          Mate phải chạy thì mới nhận được lời nhắn.
        </span>
      </span>
      {mate.can ? (
        <Button size="sm" disabled={starting} onClick={() => void start()}>
          {starting ? <Spinner className="size-3.5" /> : null}
          Bật Mate
        </Button>
      ) : null}
    </div>
  );
}

/** The first jobs, while the composer holds nothing of the person's own. */
function Jobs({ jobs, threadRef, composerRef }: Props & { readonly jobs: readonly Job[] }) {
  const { prompt } = useComposerThreadDraft(threadRef);
  const setPrompt = useComposerDraftStore((store) => store.setPrompt);
  // Emptied, the composer has most likely just sent: the server is about to
  // say that the Mate has its first job.
  const [last, setLast] = useState(prompt);
  const [sent, setSent] = useState(false);
  if (prompt !== last) {
    setLast(prompt);
    setSent(prompt === "");
  }
  useEffect(() => {
    if (!sent) return;
    const timer = setTimeout(() => setSent(false), 8000);
    return () => clearTimeout(timer);
  }, [sent]);

  if (sent || (prompt !== "" && !jobs.some((job) => job.text === prompt))) return null;
  return (
    <div className="mb-2 flex flex-wrap gap-2">
      {jobs.map((job) => (
        <Button
          key={job.title}
          size="sm"
          variant="outline"
          onClick={() => {
            setPrompt(threadRef, job.text);
            requestAnimationFrame(() => composerRef.current?.focusAtEnd());
          }}
        >
          {job.title}
        </Button>
      ))}
    </div>
  );
}
