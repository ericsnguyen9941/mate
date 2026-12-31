// mate's own first page. T3 Code opens a new thread here, which mate has not
// got: a Project's Mate is always there to talk to, so the page goes to the
// one whose talk is newest, or to one that has not talked yet.
import { ThreadId } from "@t3tools/contracts/baseSchemas";
import { useNavigate, useRouter } from "@tanstack/react-router";
import { useEffect } from "react";

import {
  useAllEnvironmentShellsBootstrapped,
  useProjects,
  useVisibleThreadShells,
} from "../state/entities";

export function MateHome() {
  const threads = useVisibleThreadShells();
  const first = useProjects()[0];
  const loaded = useAllEnvironmentShellsBootstrapped();
  const navigate = useNavigate();
  const router = useRouter();
  const newest = threads
    .filter((thread) => thread.id.startsWith("mate."))
    .reduce<(typeof threads)[number] | null>(
      (best, thread) =>
        best !== null && String(best.updatedAt) >= String(thread.updatedAt) ? best : thread,
      null,
    );
  const environmentId = newest?.environmentId ?? first?.environmentId;
  const threadId = newest?.id ?? (first && `mate.${first.id}`);

  useEffect(() => {
    if (!loaded || environmentId === undefined || threadId === undefined) return;
    if (router.state.location.pathname !== "/") return;
    void navigate({
      to: "/$environmentId/$threadId",
      params: { environmentId, threadId: ThreadId.make(threadId) },
      replace: true,
    });
  }, [environmentId, loaded, navigate, router, threadId]);

  if (!loaded || threadId !== undefined) return null;
  return (
    <div className="flex h-dvh flex-1 items-center justify-center p-8 text-center text-sm text-muted-foreground">
      Workspace này chưa có dự án nào. Thêm một dự án bằng lệnh mate project add.
    </div>
  );
}
