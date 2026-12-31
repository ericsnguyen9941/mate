// mate's side list, in place of T3 Code's one list of threads. The Projects
// stay on top, each opening its Mate; the open Crews of all of them scroll
// below, so a Crew that is done or stuck shows whatever Project is open.
import { scopedThreadKey, scopeThreadRef } from "@t3tools/client-runtime/environment";
import type { EnvironmentProject, EnvironmentThreadShell } from "@t3tools/client-runtime/state/models";
import { ThreadId } from "@t3tools/contracts/baseSchemas";
import type { ScopedThreadRef } from "@t3tools/contracts/environment";
import { useGT } from "gt-react";
import type { ReactNode } from "react";

import { cn } from "~/lib/utils";
import { useProjects, useVisibleThreadShells } from "~/state/entities";
import { useUiStateStore } from "~/uiStateStore";

import { ProjectFavicon } from "../ProjectFavicon";
import { resolveThreadLastVisitedAt } from "../Sidebar.logic";
import { SidebarGroup } from "../ui/sidebar";
import {
  RelativeTimeLabel,
  resolveSidebarThreadStatus,
  ThreadTopStatusLabel,
} from "./SidebarThreadRow";
import { useThreadIntentPrefetch } from "./useThreadIntentPrefetch";

type ListProps = {
  /** The open thread's key. */
  readonly openKey: string | null;
  readonly onOpen: (thread: ScopedThreadRef) => void;
};

export function MateProjects({ openKey, onOpen }: ListProps) {
  const projects = useProjects();
  const threads = useVisibleThreadShells();
  const mates = new Map(threads.map((thread) => [`${thread.environmentId}:${thread.id}`, thread]));
  return (
    <SidebarGroup className="pt-0">
      <Heading label="Dự án" count={projects.length} />
      <ul className="flex max-h-[45dvh] flex-col gap-px overflow-y-auto">
        {projects.map((project) => {
          const id = `mate.${project.id}`;
          const mate = mates.get(`${project.environmentId}:${id}`);
          return (
            <Row
              key={id}
              thread={scopeThreadRef(project.environmentId, ThreadId.make(id))}
              openKey={openKey}
              onOpen={onOpen}
              className="h-8 items-center"
            >
              <ProjectFavicon project={project} className="size-4 shrink-0" />
              <span className="min-w-0 flex-1 truncate font-medium" dir="auto">
                {project.title}
              </span>
              {mate ? <Status thread={mate} /> : null}
            </Row>
          );
        })}
      </ul>
    </SidebarGroup>
  );
}

export function MateCrews({ openKey, onOpen }: ListProps) {
  const projects = new Map<string, EnvironmentProject>(
    useProjects().map((project) => [`${project.environmentId}:${project.id}`, project]),
  );
  // By when it was opened, so a row keeps its place while its Crew works.
  const crews = useVisibleThreadShells()
    .filter((thread) => thread.id.startsWith("crew."))
    .toSorted((a, b) => String(b.createdAt).localeCompare(String(a.createdAt)));
  return (
    <>
      <Heading label="Crew" count={crews.length} />
      {crews.length === 0 ? (
        <p className="px-2 py-1 text-xs text-sidebar-muted-foreground">Chưa có Crew nào đang mở.</p>
      ) : null}
      <ul className="flex flex-col gap-px">
        {crews.map((crew) => {
          const project = projects.get(`${crew.environmentId}:${crew.projectId}`);
          return (
            <Row
              key={crew.id}
              thread={scopeThreadRef(crew.environmentId, crew.id)}
              openKey={openKey}
              onOpen={onOpen}
              className="flex-col gap-0.5 py-1.5"
            >
              <span className="w-full truncate" title={crew.title} dir="auto">
                {crew.title}
              </span>
              <span className="flex w-full items-center gap-1.5 text-xs text-sidebar-muted-foreground">
                {project ? <ProjectFavicon project={project} className="size-3.5 shrink-0" /> : null}
                <span className="min-w-0 flex-1 truncate" dir="auto">
                  {project?.title ?? crew.projectId}
                </span>
                <Status thread={crew} />
              </span>
            </Row>
          );
        })}
      </ul>
    </>
  );
}

function Heading({ label, count }: { readonly label: string; readonly count: number }) {
  return (
    <h2 className="flex h-7 shrink-0 items-center gap-1.5 px-2 text-xs font-medium text-sidebar-muted-foreground">
      {label}
      <span className="font-normal tabular-nums opacity-75">{count}</span>
    </h2>
  );
}

function Row({
  thread,
  openKey,
  onOpen,
  className,
  children,
}: ListProps & {
  readonly thread: ScopedThreadRef;
  readonly className: string;
  readonly children: ReactNode;
}) {
  const open = scopedThreadKey(thread) === openKey;
  const prefetch = useThreadIntentPrefetch(thread);
  return (
    <li className="list-none">
      <button
        type="button"
        aria-current={open ? "page" : undefined}
        onClick={() => onOpen(thread)}
        {...prefetch}
        className={cn(
          "flex w-full min-w-0 cursor-pointer gap-2 rounded-md px-2 text-left text-sm text-sidebar-foreground outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring",
          open ? "bg-sidebar-row-active" : "hover:bg-sidebar-row-hover",
          className,
        )}
      >
        {children}
      </button>
    </li>
  );
}

/** What the thread is at, or when it last said something. */
function Status({ thread }: { readonly thread: EnvironmentThreadShell }) {
  const gt = useGT();
  const key = scopedThreadKey(scopeThreadRef(thread.environmentId, thread.id));
  const visited = useUiStateStore((state) => state.threadLastVisitedAtById[key]);
  const { status, topStatus } = resolveSidebarThreadStatus(
    thread,
    resolveThreadLastVisitedAt(thread.lastVisitedAt, visited),
    null,
    gt,
  );
  return (
    <span className="shrink-0 text-xs text-sidebar-muted-foreground tabular-nums">
      {topStatus ? (
        <ThreadTopStatusLabel topStatus={topStatus} status={status} thread={thread} />
      ) : (
        <RelativeTimeLabel timestamp={thread.updatedAt} />
      )}
    </span>
  );
}
