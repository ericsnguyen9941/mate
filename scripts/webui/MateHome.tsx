// mate's own first page. T3 Code opens a new thread here, which mate has not
// got: a Project's Mate is always there to talk to, so the page goes to the
// one whose talk is newest, or to one that has not talked yet. With no Project
// it is where the first one is made, and stays so until that one's Mate opens.
import { ThreadId } from "@t3tools/contracts/baseSchemas";
import { useNavigate, useRouter } from "@tanstack/react-router";
import { useEffect, useState } from "react";

import {
  useAllEnvironmentProjectSnapshotsReady,
  useProjects,
  useVisibleThreadShells,
} from "../state/entities";
import { MateOnboard } from "./MateOnboard";
import { useOpenNewMate } from "./MateAddProject";

export function MateHome() {
  const threads = useVisibleThreadShells();
  const first = useProjects()[0];
  // Not what the browser kept from last time, which may be of another workspace.
  const loaded = useAllEnvironmentProjectSnapshotsReady();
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
  const openMate = useOpenNewMate();
  const [onboarding, setOnboarding] = useState(false);
  if (loaded && threadId === undefined && !onboarding) setOnboarding(true);

  useEffect(() => {
    if (onboarding || !loaded || environmentId === undefined || threadId === undefined) return;
    if (router.state.location.pathname !== "/") return;
    void navigate({
      to: "/$environmentId/$threadId",
      params: { environmentId, threadId: ThreadId.make(threadId) },
      replace: true,
    });
  }, [environmentId, loaded, navigate, onboarding, router, threadId]);

  return onboarding ? <MateOnboard onAdded={openMate} /> : null;
}
