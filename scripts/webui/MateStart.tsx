// mate's own, over the composer of a Mate: a Mate that is off is turned on
// here (docs/plans/app-design.md, 4.3). mate's server (internal/webapp/setup.go)
// says whether it is.
import type { ScopedThreadRef } from "@t3tools/contracts/environment";
import { PowerIcon } from "lucide-react";
import { useCallback, useEffect, useState } from "react";

import { sentence } from "../MateSetup";
import { Button } from "../ui/button";
import { Spinner } from "../ui/spinner";
import { toastManager } from "../ui/toast";

type Mate = { readonly off: boolean; readonly can: boolean };

const ENDPOINT = "/api/mate/mate";

export function MateStart({ threadRef }: { readonly threadRef: ScopedThreadRef | null }) {
  const threadId = threadRef?.threadId;
  if (!threadId?.startsWith("mate.")) return null;
  return <OfMate key={threadId} threadId={threadId} />;
}

function OfMate({ threadId }: { readonly threadId: string }) {
  const [mate, setMate] = useState<Mate | null>(null);
  const [starting, setStarting] = useState(false);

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

  if (!mate?.off) return null;
  return (
    <div className="mb-2 flex items-center gap-3 rounded-xl border bg-card px-3.5 py-2.5 text-sm text-card-foreground">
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
