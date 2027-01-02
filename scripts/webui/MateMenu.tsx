// mate's own: what a right click on a Project or a Crew in the side list
// offers. mate's server (internal/webapp/project.go, crew.go) does it; what
// cuts an agent's work short asks first.
import type { EnvironmentProject } from "@t3tools/client-runtime/state/models";
import { ThreadId } from "@t3tools/contracts/baseSchemas";
import type { ScopedThreadRef } from "@t3tools/contracts/environment";
import { useNavigate } from "@tanstack/react-router";

import { ensureLocalApi } from "~/localApi";
import { useProjects, useVisibleThreadShells } from "~/state/entities";

import { sentence } from "./MateSetup";
import { toastManager } from "./ui/toast";

export type Position = { readonly x: number; readonly y: number };

async function ask<Answer>(path: string, body?: object): Promise<Answer> {
  const answer = await fetch(
    `/api/mate/${path}`,
    body && {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    },
  );
  const said = (await answer.json()) as Answer & { readonly error?: string };
  if (!answer.ok) throw new Error(said.error ?? answer.statusText);
  return said;
}

/** Has mate do it, with a word on the page while it takes its time. */
async function run(doing: string, done: string, path: string, body: object, say = sentence) {
  const toast = toastManager.add({ type: "loading", title: doing, timeout: 0 });
  try {
    await ask(path, body);
    toastManager.add({ type: "success", title: done });
    return true;
  } catch (cause) {
    toastManager.add({ type: "error", title: "Chưa xong", description: say(cause) });
    return false;
  } finally {
    toastManager.close(toast);
  }
}

type Deed = "restart" | "remove" | "delete";

const DEEDS: Record<
  Deed,
  { readonly question: (name: string) => string; readonly doing: string; readonly done: string }
> = {
  restart: {
    question: (name) =>
      `Khởi động lại Mate và mọi Crew đang chạy của ${name}?\nViệc đang làm dở bị ngắt ngay. Agent nào cũng chạy tiếp trong đúng cuộc trò chuyện cũ.`,
    doing: "Đang khởi động lại",
    done: "Mate và Crew đã chạy lại",
  },
  remove: {
    question: (name) =>
      `Gỡ ${name} khỏi mate?\nMate và Crew của dự án dừng lại. Code, trí nhớ và lịch sử vẫn còn trên máy, thêm lại đúng tên này là có lại.\nCòn Crew có việc chưa merge thì mate không gỡ.`,
    doing: "Đang gỡ",
    done: "Đã gỡ",
  },
  delete: {
    question: (name) =>
      `Xóa ${name}?\nMate và Crew của dự án dừng lại. Trí nhớ, bảng việc và lịch sử Crew vào Thùng rác của máy. Code giữ nguyên.\nCòn Crew có việc chưa merge thì mate không xóa.`,
    doing: "Đang xóa",
    done: "Đã xóa",
  },
};

/** The menu of a Project: look at it alone, start it over, take it away. */
export function useProjectMenu(onOpen: (thread: ScopedThreadRef) => void) {
  const projects = useProjects();
  const threads = useVisibleThreadShells();
  const navigate = useNavigate();
  return async (
    project: EnvironmentProject,
    at: Position,
    look: { readonly alone: boolean; readonly toggle: () => void },
    isOpen: boolean,
  ) => {
    const { can } = await ask<{ can: boolean }>("project").catch(() => ({ can: false }));
    const items = [
      ...(projects.length > 1
        ? [{ id: "look" as const, label: look.alone ? "Xem mọi dự án" : "Chỉ xem dự án này" }]
        : []),
      ...(can
        ? [
            {
              id: "restart" as const,
              label: "Khởi động lại Mate và Crew…",
              separatorBefore: projects.length > 1,
            },
            { id: "remove" as const, label: "Gỡ khỏi mate…", separatorBefore: true },
            { id: "delete" as const, label: "Xóa dự án…", destructive: true },
          ]
        : []),
    ];
    if (items.length === 0) return;
    const api = ensureLocalApi();
    const picked = await api.contextMenu.show<"look" | Deed>(items, at);
    if (picked === null) return;
    if (picked === "look") return look.toggle();
    const { question, doing, done } = DEEDS[picked];
    const sure = await api.dialogs.confirm(
      question(project.title),
      picked === "delete" ? { variant: "destructive" } : undefined,
    );
    if (!sure) return;
    const say = (cause: unknown) => {
      const left = /unlanded-work: crew ([^.]+)\./.exec(cause instanceof Error ? cause.message : "")?.[1];
      if (!left) return sentence(cause);
      const crews = left.split(", crew ").map((crew) => {
        const id = `crew.${project.id}.${crew}`;
        const title = threads.find((thread) => thread.environmentId === project.environmentId && thread.id === id)?.title;
        return `"${title ?? crew}"`;
      });
      return `Còn việc chưa merge ở Crew ${crews.join(", ")}. Merge hoặc đóng Crew đó trước. Chưa có gì bị dừng.`;
    };
    const went = await run(
      `${doing} ${project.title}…`,
      `${done}: ${project.title}`,
      "project",
      { project: project.id, action: picked },
      say,
    );
    if (!went || picked === "restart") return;
    // Or adding it again would hide all the others.
    if (look.alone) look.toggle();
    if (!isOpen) return;
    // What was open is gone: on to another Project's Mate, or the first steps.
    const next = projects.find((other) => other.id !== project.id);
    if (next) {
      onOpen({ environmentId: next.environmentId, threadId: ThreadId.make(`mate.${next.id}`) });
    } else {
      await navigate({ to: "/" });
    }
  };
}

const CHOICES = [200_000, 300_000, 400_000, 500_000, 700_000] as const;
const size = (tokens: number) => `${Math.round(tokens / 1000)}k`;

/** The menu of a Crew: how large its context grows before it compacts. */
export async function openCrewMenu(thread: ScopedThreadRef, title: string, at: Position) {
  const { compact } = await ask<{ compact?: { own: number; standard: number } }>(
    `crew?thread=${encodeURIComponent(thread.threadId)}`,
  ).catch(() => ({ compact: undefined }));
  const api = ensureLocalApi();
  const head = { id: "", label: "Tự compact khi context tới", header: true };
  if (!compact) {
    await api.contextMenu.show(
      [head, { id: "none", label: "Chưa chỉnh được với Crew này", disabled: true }],
      at,
    );
    return;
  }
  const standard = compact.standard > 0 ? size(compact.standard) : "agent tự chọn";
  const own = CHOICES.some((tokens) => tokens === compact.own) || compact.own === 0 ? [] : [compact.own];
  const picked = await api.contextMenu.show(
    [
      head,
      { id: "0", label: `Như cả thư mục làm việc (${standard})`, checked: compact.own === 0 },
      ...[...CHOICES, ...own]
        .toSorted((a, b) => a - b)
        .map((tokens) => ({ id: String(tokens), label: size(tokens), checked: compact.own === tokens })),
    ],
    at,
  );
  if (picked === null || Number(picked) === compact.own) return;
  const tokens = Number(picked);
  const level = tokens === 0 ? standard : size(tokens);
  const sure = await api.dialogs.confirm(
    `Đổi mức tự compact của Crew "${title}" thành ${level}?\nAgent khởi động lại để nhận mức mới. Lệnh đang chạy dở bị ngắt, rồi Crew làm tiếp trong đúng cuộc trò chuyện cũ.`,
  );
  if (!sure) return;
  await run("Đang đổi mức compact…", `Crew tự compact ở ${level}`, "crew", {
    thread: thread.threadId,
    action: "context",
    tokens,
  });
}
