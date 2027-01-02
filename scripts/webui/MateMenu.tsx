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

/** A chat a restart put away: a thread of its own, and when it ended. */
export type OldChat = { readonly thread: string; readonly at: string };

/** When a chat put away ended, as the menu and the page name it. */
export function endedAt(chat: OldChat) {
  const at = new Date(chat.at);
  const time = at.toLocaleTimeString("vi-VN", { hour: "2-digit", minute: "2-digit" });
  return at.toDateString() === new Date().toDateString()
    ? `${time} hôm nay`
    : `${time} ${at.toLocaleDateString("vi-VN")}`;
}

/** The chats put away, each to open and read: nothing where there are none. */
const oldChats = (chats: readonly OldChat[] = []) =>
  chats.length === 0
    ? []
    : [
        {
          id: "chats",
          label: "Chat đã lưu trữ",
          separatorBefore: true,
          children: chats.map((chat) => ({ id: chat.thread, label: `Tới ${endedAt(chat)}` })),
        },
      ];

type Deed = "restart" | "remove" | "delete";

const DEEDS: Record<
  Deed,
  { readonly question: (name: string) => string; readonly doing: string; readonly done: string }
> = {
  restart: {
    question: (name) =>
      `Khởi động lại Mate và mọi Crew đang chạy của ${name}?\nViệc đang làm dở bị ngắt ngay. Chat cũ vào lưu trữ và khung chat bắt đầu lại, còn agent vẫn nhớ việc cũ để làm tiếp.`,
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
    const { can, chats } = await ask<{ can: boolean; chats?: OldChat[] }>(
      `project?project=${encodeURIComponent(project.id)}`,
    ).catch(() => ({ can: false, chats: [] }));
    const items = [
      ...(projects.length > 1
        ? [{ id: "look", label: look.alone ? "Xem mọi dự án" : "Chỉ xem dự án này" }]
        : []),
      ...(can
        ? [
            {
              id: "restart",
              label: "Khởi động lại Mate và Crew…",
              separatorBefore: projects.length > 1,
            },
            ...oldChats(chats),
            { id: "remove", label: "Gỡ khỏi mate…", separatorBefore: true },
            { id: "delete", label: "Xóa dự án…", destructive: true },
          ]
        : oldChats(chats)),
    ];
    if (items.length === 0) return;
    const api = ensureLocalApi();
    const choice = await api.contextMenu.show<string>(items, at);
    if (choice === null) return;
    if (choice === "look") return look.toggle();
    if (!(choice in DEEDS)) {
      onOpen({ environmentId: project.environmentId, threadId: ThreadId.make(choice) });
      return;
    }
    const picked = choice as Deed;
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

/** The menu of a Crew: how large its context grows before it compacts, and its old chats. */
export async function openCrewMenu(
  thread: ScopedThreadRef,
  title: string,
  at: Position,
  onOpen: (thread: ScopedThreadRef) => void,
) {
  const { compact, chats } = await ask<{
    compact?: { own: number; standard: number };
    chats?: OldChat[];
  }>(`crew?thread=${encodeURIComponent(thread.threadId)}`).catch(() => ({
    compact: undefined,
    chats: [],
  }));
  const api = ensureLocalApi();
  const head = { id: "", label: "Tự compact khi context tới", header: true };
  if (!compact) {
    const old = await api.contextMenu.show<string>(
      [
        head,
        { id: "none", label: "Chưa chỉnh được với Crew này", disabled: true },
        ...oldChats(chats),
      ],
      at,
    );
    if (old !== null) onOpen({ ...thread, threadId: ThreadId.make(old) });
    return;
  }
  const standard = compact.standard > 0 ? size(compact.standard) : "agent tự chọn";
  const own = CHOICES.some((tokens) => tokens === compact.own) || compact.own === 0 ? [] : [compact.own];
  const picked = await api.contextMenu.show<string>(
    [
      head,
      { id: "0", label: `Như cả thư mục làm việc (${standard})`, checked: compact.own === 0 },
      ...[...CHOICES, ...own]
        .toSorted((a, b) => a - b)
        .map((tokens) => ({ id: String(tokens), label: size(tokens), checked: compact.own === tokens })),
      ...oldChats(chats),
    ],
    at,
  );
  if (picked?.includes("@")) return onOpen({ ...thread, threadId: ThreadId.make(picked) });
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
