// mate's own: what the captain does to a Crew beside talking to it. It asks
// mate's server (internal/webapp/crew.go) what can be done now, and says what
// came of it in the server's words.
import type { ScopedThreadRef } from "@t3tools/contracts/environment";
import { ThreadId } from "@t3tools/contracts/baseSchemas";
import { useNavigate } from "@tanstack/react-router";
import { EllipsisIcon, GitMergeIcon, RotateCcwIcon, XIcon } from "lucide-react";
import { useCallback, useEffect, useState } from "react";

import { ensureLocalApi } from "~/localApi";
import { Button } from "../ui/button";
import { Menu, MenuItem, MenuPopup, MenuTrigger } from "../ui/menu";
import { Spinner } from "../ui/spinner";
import { toastManager } from "../ui/toast";

type Action = "merge" | "restart_crew" | "stop" | "rebase";
// `pr`: merging this Crew merges its pull request on GitHub.
type Crew = { readonly base?: string; readonly can: readonly Action[]; readonly pr?: boolean };

const ENDPOINT = "/api/mate/crew";
const NONE: Crew = { can: [] };

const QUESTIONS: Record<Action, (base: string, pr: boolean) => string> = {
  merge: (base, pr) =>
    `${pr ? "Merge PR của Crew này trên GitHub" : `Merge nhánh của Crew này vào ${base}`}?\nXong thì Crew đóng lại, nhánh và thư mục làm việc của nó được dọn.`,
  restart_crew: () =>
    "Khởi động lại Crew này?\nAgent chạy trong phiên mới và đọc lại brief. Code đang làm giữ nguyên, nhưng nó không nhớ cuộc trò chuyện cũ. Chat cũ vào lưu trữ.",
  rebase: (base) =>
    `Chưa merge được, vì ${base} đã có commit mới.\nNhờ Crew đưa nhánh lên ${base} mới và kiểm lại? Khi nó báo xong thì bấm Merge lần nữa.`,
  stop: () =>
    "Đóng Crew này?\nNhánh và thư mục làm việc của nó được dọn. Còn việc chưa merge thì mate từ chối và giữ nguyên mọi thứ.",
};

const DONE: Record<Action, string> = {
  merge: "Đã merge",
  restart_crew: "Crew đang chạy lại",
  rebase: "Đã nhờ Crew",
  stop: "Đã đóng Crew",
};

export function MateCrewActions({ threadRef }: { readonly threadRef: ScopedThreadRef }) {
  const { environmentId, threadId } = threadRef;
  const navigate = useNavigate();
  const [crew, setCrew] = useState<Crew>(NONE);
  const [running, setRunning] = useState<Action | null>(null);

  const refresh = useCallback(async () => {
    const answer = await fetch(`${ENDPOINT}?thread=${encodeURIComponent(threadId)}`);
    return answer.ok ? ((await answer.json()) as Crew) : null;
  }, [threadId]);

  useEffect(() => {
    if (!threadId.startsWith("crew.")) return;
    let left = false;
    const look = () => {
      if (document.hidden) return;
      refresh().then(
        (now) => {
          if (!left && now) setCrew(now);
        },
        () => {},
      );
    };
    look();
    const timer = setInterval(look, 4000);
    document.addEventListener("visibilitychange", look);
    return () => {
      left = true;
      clearInterval(timer);
      document.removeEventListener("visibilitychange", look);
      setCrew(NONE);
    };
  }, [refresh, threadId]);

  const run = async (action: Action) => {
    const sure = await ensureLocalApi().dialogs.confirm(
      QUESTIONS[action](crew.base ?? "nhánh chính", crew.pr === true),
      action === "stop" ? { variant: "destructive" } : undefined,
    );
    if (!sure) return;
    setRunning(action);
    try {
      const answer = await fetch(ENDPOINT, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ thread: threadId, action }),
      });
      const { said, error } = (await answer.json()) as { said?: string; error?: string };
      if (action === "merge" && error?.includes("needs-rebase")) {
        await run("rebase");
        return;
      }
      if (error !== undefined) throw new Error(error);
      toastManager.add({
        type: "success",
        title: DONE[action],
        description: said?.split("\n")[0],
      });
      if (action === "restart_crew" || action === "rebase") {
        setCrew((await refresh()) ?? NONE);
        return;
      }
      // The Crew is gone from the list; its Mate is who to talk to next.
      const project = threadId.split(".")[1];
      await navigate({
        to: "/$environmentId/$threadId",
        params: { environmentId, threadId: ThreadId.make(`mate.${project}`) },
      });
    } catch (cause) {
      toastManager.add({
        type: "error",
        title: "Chưa xong",
        description: cause instanceof Error ? cause.message : String(cause),
      });
    } finally {
      setRunning(null);
    }
  };

  const more = crew.can.filter((action) => action !== "merge");
  if (crew.can.length === 0) return null;
  return (
    <div className="flex shrink-0 items-center gap-1">
      {crew.can.includes("merge") ? (
        <Button
          size="compact"
          variant="outline"
          disabled={running !== null}
          onClick={() => void run("merge")}
        >
          {running === "merge" ? <Spinner className="size-3.5" /> : <GitMergeIcon />}
          Merge
        </Button>
      ) : null}
      {more.length > 0 ? (
        <Menu>
          <MenuTrigger
            render={
              <Button
                size="icon-xs"
                variant="ghost-muted"
                aria-label="Việc khác với Crew"
                disabled={running !== null}
              />
            }
          >
            {running !== null && running !== "merge" ? <Spinner className="size-3.5" /> : <EllipsisIcon />}
          </MenuTrigger>
          <MenuPopup align="end">
            {more.includes("restart_crew") ? (
              <MenuItem onClick={() => void run("restart_crew")}>
                <RotateCcwIcon />
                Khởi động lại…
              </MenuItem>
            ) : null}
            {more.includes("stop") ? (
              <MenuItem variant="destructive" onClick={() => void run("stop")}>
                <XIcon />
                Đóng Crew…
              </MenuItem>
            ) : null}
          </MenuPopup>
        </Menu>
      ) : null}
    </div>
  );
}
