// mate's side list, in place of T3 Code's one list of threads and its search
// (docs/plans/app-design.md, 4.1). The Projects stay on top, each opening its
// Mate; the open Crews of all of them scroll below, so a Crew that is done or
// stuck shows whatever Project is open. Or the captain looks at one Project
// only, and the rest is a line that says how many of them ask something.
import { scopedThreadKey, scopeThreadRef } from "@t3tools/client-runtime/environment";
import type { EnvironmentProject, EnvironmentThreadShell } from "@t3tools/client-runtime/state/models";
import { ThreadId } from "@t3tools/contracts/baseSchemas";
import type { ScopedThreadRef } from "@t3tools/contracts/environment";
import * as Schema from "effect/Schema";
import { useGT } from "gt-react";
import { FocusIcon, ListChecksIcon, type LucideIcon } from "lucide-react";
import type { ReactNode } from "react";

import { useLocalStorage } from "~/hooks/useLocalStorage";
import { cn } from "~/lib/utils";
import { useProjects, useVisibleThreadShells } from "~/state/entities";
import { useUiStateStore } from "~/uiStateStore";

import { MateAddProject } from "../MateAddProject";
import { closeBoard, toggleBoard, useBoardShown } from "../MateBoard";
import { openCrewMenu, type Position, useProjectMenu } from "../MateMenu";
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

const ONLY_KEY = "mate:only-project";
const ONLY_SCHEMA = Schema.NullOr(Schema.String);

const projectKey = (project: EnvironmentProject) => `${project.environmentId}:${project.id}`;

/** The one Project to show, null for all: kept for the next time the app opens. */
function useOnlyProject() {
  const projects = useProjects();
  const [kept, keep] = useLocalStorage<string | null, string | null>(ONLY_KEY, null, ONLY_SCHEMA);
  // One that has left the workspace, or that is alone in it, hides nothing.
  const only = projects.length > 1 ? projects.find((project) => projectKey(project) === kept) : null;
  return { projects, only: only ?? null, keep };
}

export function MateProjects({ openKey, onOpen }: ListProps) {
  const { projects, only, keep } = useOnlyProject();
  const board = useBoardShown(openKey);
  const openMenu = useProjectMenu(onOpen);
  const threads = useVisibleThreadShells();
  const mates = new Map(threads.map((thread) => [`${thread.environmentId}:${thread.id}`, thread]));
  const mateOf = (project: EnvironmentProject) =>
    mates.get(`${project.environmentId}:mate.${project.id}`);
  const others = only ? projects.filter((project) => project !== only) : [];
  const asking = others.filter((project) => mateOf(project)?.hasPendingUserInput).length;
  return (
    <SidebarGroup className="pt-2">
      <Heading label="Dự án" count={only ? null : projects.length} aside={<MateAddProject />} />
      <ul className="flex max-h-[45dvh] flex-col gap-px overflow-y-auto">
        {(only ? [only] : projects).map((project) => {
          const mate = mateOf(project);
          const thread = scopeThreadRef(project.environmentId, ThreadId.make(`mate.${project.id}`));
          const open = scopedThreadKey(thread) === openKey;
          const look = () => keep(only ? null : projectKey(project));
          // Its Mate, one of its Crews, or an old chat: a Project's name has no dot and no @.
          const within = openKey?.split(":").at(-1)?.split(/[.@]/)[1] === project.id;
          return (
            <Row
              key={project.id}
              thread={thread}
              openKey={openKey}
              onOpen={onOpen}
              onMenu={(at) => void openMenu(project, at, { alone: only !== null, toggle: look }, within)}
              className="h-8 items-center"
              aside={
                <>
                  <Toggle
                    icon={ListChecksIcon}
                    label={`Bảng trực của ${project.title}`}
                    pressed={board === scopedThreadKey(thread)}
                    shown={open}
                    onClick={() => toggleBoard(thread, openKey, onOpen)}
                  />
                  {projects.length > 1 ? (
                    <Toggle
                      icon={FocusIcon}
                      label={`Chỉ xem ${project.title}`}
                      pressed={only !== null}
                      shown={open}
                      onClick={look}
                    />
                  ) : null}
                  {mate && mate.itemCount > 0 ? <Status thread={mate} /> : null}
                </>
              }
            >
              <ProjectFavicon project={project} className="size-4 shrink-0" />
              <span className="min-w-0 flex-1 truncate font-medium" dir="auto">
                {project.title}
              </span>
            </Row>
          );
        })}
      </ul>
      {only ? (
        <button
          type="button"
          onClick={() => keep(null)}
          className="mt-px flex h-7 w-full min-w-0 cursor-pointer items-center rounded-md px-2 text-left text-xs text-sidebar-muted-foreground outline-none hover:bg-sidebar-row-hover hover:text-sidebar-foreground focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring"
        >
          <span className="truncate tabular-nums">
            {others.length} dự án khác{asking > 0 ? ` · ${asking} đang hỏi` : ""}
          </span>
        </button>
      ) : null}
    </SidebarGroup>
  );
}

export function MateCrews({ openKey, onOpen }: ListProps) {
  const { projects, only } = useOnlyProject();
  const byKey = new Map(projects.map((project) => [projectKey(project), project]));
  // By when it was opened, so a row keeps its place while its Crew works.
  const crews = useVisibleThreadShells()
    .filter((thread) => thread.id.startsWith("crew."))
    .filter((crew) => !only || `${crew.environmentId}:${crew.projectId}` === projectKey(only))
    .toSorted((a, b) => String(b.createdAt).localeCompare(String(a.createdAt)));
  return (
    <>
      <Heading label="Crew" count={crews.length} />
      {crews.length === 0 ? (
        <p className="px-2 py-1 text-xs text-sidebar-muted-foreground">Chưa có Crew nào đang mở.</p>
      ) : null}
      <ul className="flex flex-col gap-px">
        {crews.map((crew) => {
          const project = byKey.get(`${crew.environmentId}:${crew.projectId}`);
          return (
            <Row
              key={crew.id}
              thread={scopeThreadRef(crew.environmentId, crew.id)}
              openKey={openKey}
              onOpen={onOpen}
              onMenu={(at) => void openCrewMenu(scopeThreadRef(crew.environmentId, crew.id), crew.title, at, onOpen)}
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

function Heading({
  label,
  count,
  aside,
}: {
  readonly label: string;
  readonly count: number | null;
  readonly aside?: ReactNode;
}) {
  return (
    <h2 className="flex h-7 shrink-0 items-center gap-1.5 px-2 text-xs font-medium text-sidebar-muted-foreground">
      {label}
      {count === null ? null : (
        <span className="font-normal tabular-nums opacity-75">{count}</span>
      )}
      {aside}
    </h2>
  );
}

/** A row opens its thread wherever it is pressed but on what stands aside. */
function Row({
  thread,
  openKey,
  onOpen,
  onMenu,
  className,
  aside,
  children,
}: ListProps & {
  readonly thread: ScopedThreadRef;
  readonly onMenu: (at: Position) => void;
  readonly className: string;
  readonly aside?: ReactNode;
  readonly children: ReactNode;
}) {
  const open = scopedThreadKey(thread) === openKey;
  const prefetch = useThreadIntentPrefetch(thread);
  return (
    <li
      onContextMenu={(event) => {
        event.preventDefault();
        onMenu({ x: event.clientX, y: event.clientY });
      }}
      className={cn(
        "group/row relative flex min-w-0 list-none items-center rounded-md text-sm text-sidebar-foreground",
        open ? "bg-sidebar-row-active" : "hover:bg-sidebar-row-hover",
      )}
    >
      <button
        type="button"
        aria-current={open ? "page" : undefined}
        onClick={() => {
          closeBoard(); // a row opens the talk, also the one a board is over
          onOpen(thread);
        }}
        {...prefetch}
        className={cn(
          "flex min-w-0 flex-1 cursor-pointer gap-2 px-2 text-left outline-none after:absolute after:inset-0 after:rounded-md focus-visible:after:ring-1 focus-visible:after:ring-ring focus-visible:after:ring-inset",
          className,
        )}
      >
        {children}
      </button>
      {aside ? <div className="flex shrink-0 items-center gap-0.5 pr-2">{aside}</div> : null}
    </li>
  );
}

/** An icon on a row, seen when the row is pointed at, in focus or open, or while it is on. */
function Toggle({
  icon: Icon,
  label,
  pressed,
  shown,
  onClick,
}: {
  readonly icon: LucideIcon;
  readonly label: string;
  readonly pressed: boolean;
  readonly shown: boolean;
  readonly onClick: () => void;
}) {
  return (
    <button
      type="button"
      aria-pressed={pressed}
      aria-label={label}
      title={label}
      onClick={onClick}
      className={cn(
        "z-10 size-6 cursor-pointer items-center justify-center rounded-md outline-none focus-visible:ring-1 focus-visible:ring-ring focus-visible:ring-inset",
        pressed
          ? "bg-black/9 text-sidebar-foreground dark:bg-white/16"
          : "text-sidebar-muted-foreground hover:text-sidebar-foreground",
        pressed || shown
          ? "flex"
          : "hidden group-focus-within/row:flex group-hover/row:flex [@media(hover:none)]:flex",
      )}
    >
      <Icon aria-hidden className="size-3.5" />
    </button>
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
    <span className="pointer-events-none shrink-0 pl-1 text-xs text-sidebar-muted-foreground tabular-nums">
      {topStatus ? (
        <ThreadTopStatusLabel topStatus={topStatus} status={status} thread={thread} />
      ) : (
        <RelativeTimeLabel timestamp={thread.updatedAt} />
      )}
    </span>
  );
}
