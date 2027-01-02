#!/usr/bin/env python3
"""Make T3 Code's web app mate's page: its own name and mark, and none of the
controls mate's server does not answer. Run in a clean checkout of the commit
build.sh pins; an edit that no longer fits stops the build."""
import os
import re
import shutil
import sys

WEB = "apps/web/"
SRC = WEB + "src/"


def edit(path, *subs):
    with open(path) as f:
        text = f.read()
    for old, new in subs:
        if text.count(old) != 1:
            sys.exit(f"patch: {path}: {text.count(old)} places, not one, read: {old[:80]!r}")
        text = text.replace(old, new)
    with open(path, "w") as f:
        f.write(text)


def cut(path, start, end, new):
    with open(path) as f:
        text = f.read()
    a = text.index(start)
    z = text.index(end, a) + len(end)
    with open(path, "w") as f:
        f.write(text[:a] + new + text[z:])


# mate's star, the first path of docs/readme/logo-dark.svg.
STAR = ("M13.39 17.55L18.48 20.31L16.45 23.85L11.54 20.80L11.71 26.58L7.64 26.58L7.79 20.80"
        "L2.88 23.85L0.86 20.31L5.95 17.55L0.86 14.80L2.88 11.27L7.79 14.30L7.64 8.54L11.71 8.54"
        "L11.54 14.30L16.45 11.27L18.48 14.80L13.39 17.55Z")

edit(SRC + "components/T3Wordmark.tsx",
     ('import { T3_WORDMARK_PATH } from "./t3WordmarkPath";\n\n', ""),
     ('viewBox="15.5309 37 94.3941 56.96"', 'viewBox="0.4 7.9 18.6 19.3"'),
     ("d={T3_WORDMARK_PATH}", f'd="{STAR}"'))
edit(SRC + "components/ui/standalone-page.tsx",
     ('tracking-tight">Code</span>', 'tracking-tight">mate</span>'))

# One name, with no release channel after it.
edit(SRC + "branding.logic.ts",
     ('if (input.stageLabel.trim().toLowerCase() === "latest") {', 'if (input.stageLabel.trim().toLowerCase() !== "nightly") {'))
icons = os.path.join(os.path.dirname(os.path.abspath(__file__)), "icons")
for name in os.listdir(icons):
    shutil.copy(os.path.join(icons, name), WEB + "public/" + name)
shutil.copy(os.path.join(icons, "apple-touch-icon.png"), "assets/prod/t3-black-web-apple-touch-180.png")

# The side list: the name, and no pages mate does not serve.
edit(SRC + "components/sidebar/SidebarChrome.tsx",
     ('aria-label="T3" className="h-[1cap] w-auto shrink-0"',
      'aria-hidden className="size-3.5 shrink-0 self-center text-[#e77859]"'),
     ('{"Code"}', '{"mate"}'),
     ("function SidebarBrandMark(", "const MATE_SERVES: boolean = false;\n\nfunction SidebarBrandMark("),
     ('{!hiddenEntries.includes("usage") ? (', '{MATE_SERVES && !hiddenEntries.includes("usage") ? ('),
     ("""          <SidebarUtilityItem
            icon={
              <>
                <GiftIcon />""", """          {MATE_SERVES ? <SidebarUtilityItem
            icon={
              <>
                <GiftIcon />"""),
     ("""            onClick={handleWrappedClick}
          />""", """            onClick={handleWrappedClick}
          /> : null}"""))
edit(SRC + "state/environments.ts",
     ("return useAtomValue(environmentSummaries.pullRequestsSupportedAtom);", "return false;"),
     ("return useAtomValue(environmentSummaries.issuesSupportedAtom);", "return false;"))

# A Mate opens its Crews itself, and mate keeps which are open: no new thread,
# no settling, snoozing, pinning or renaming one.
edit(SRC + "components/ChatView.tsx",
     ("{...(poppedOut ? {} : { onNewThreadInProject: handleNewThreadInActiveProjectStable })}", ""))
edit(SRC + "components/chat/ChatHeader.tsx",
     ("          ) : isServerThread ? (\n            <SharedTooltipTrigger",
      "          ) : isServerThread && MATE_THREAD_MENU ? (\n            <SharedTooltipTrigger"),
     ("    if (renamingTitle !== null) return;\n    if (!isServerThread && onOpenProjectSettings",
      "    if (!MATE_THREAD_MENU || renamingTitle !== null) return;\n    if (!isServerThread && onOpenProjectSettings"))
# No fork, and no reply that quotes: mate takes words and files only.
edit(SRC + "components/chat/TimelineAssistantRows.tsx",
     ("  if (!canFork || onForkFromRun === undefined", "  if (!MATE_ANSWERS || !canFork || onForkFromRun === undefined"),
     ("  if (!threadRef || !onReplyToResponse ||", "  if (!MATE_ANSWERS || !threadRef || !onReplyToResponse ||"))
with open(SRC + "components/chat/TimelineAssistantRows.tsx", "a") as f:
    f.write("\nconst MATE_ANSWERS: boolean = false;\n")
own = os.path.dirname(os.path.abspath(__file__))
# The side list is mate's: the Projects on top, the open Crews below, and no
# search. What searched goes with its box: nothing else opens it.
shutil.copy(os.path.join(own, "MateSidebar.tsx"), SRC + "components/sidebar/MateSidebar.tsx")
cut(SRC + "components/Sidebar.tsx",
    "        fixedHeader={\n          <SidebarGroup\n", "          </SidebarGroup>\n        }\n",
    "        fixedHeader={<MateProjects openKey={routeRowThreadKey} onOpen={navigateToThread} />}\n")
edit(SRC + "components/Sidebar.tsx",
     ('import { SidebarThreadHeader } from "./sidebar/SidebarThreadHeader";\n',
      'import { MateCrews, MateProjects } from "./sidebar/MateSidebar";\nimport { SidebarThreadHeader } from "./sidebar/SidebarThreadHeader";\n'),
     ("export default function Sidebar({", "const MATE_LISTS: boolean = true;\n\nexport default function Sidebar({"),
     ("          {showEmptyState ? (\n", "          {showEmptyState && !MATE_LISTS ? (\n"),
     ("          {showThreadList ? (\n            <DndContext\n",
      "          {showThreadList && MATE_LISTS ? (\n            <MateCrews openKey={routeRowThreadKey} onOpen={navigateToThread} />\n          ) : showThreadList ? (\n            <DndContext\n"))
# A Project's board takes the place of the chat, which stays mounted under it,
# and "Trả lời" on it brings up the question it names.
shutil.copy(os.path.join(own, "MateBoard.tsx"), SRC + "components/MateBoard.tsx")
shutil.copy(os.path.join(own, "MateMenu.tsx"), SRC + "components/MateMenu.tsx")
edit(SRC + "components/ChatView.tsx",
     ('import { ChatHeader } from "./chat/ChatHeader";\n', 'import { ChatHeader } from "./chat/ChatHeader";\nimport { UnderBoard } from "./MateBoard";\n'),
     ("export default function ChatView(props: ChatViewProps) {\n",
      """export default function ChatView(props: ChatViewProps) {
  return (
    <UnderBoard environmentId={props.environmentId} threadId={props.threadId}>
      <Chat {...props} />
    </UnderBoard>
  );
}

function Chat(props: ChatViewProps) {
"""))
edit(SRC + "components/chat/usePendingThreadRequests.ts",
     ('import { toastManager } from "../ui/toast";\n', 'import { usePickedFirst } from "../MateBoard";\nimport { toastManager } from "../ui/toast";\n'),
     ("  const pendingUserInputs =\n    pendingRequests.userInputs.length === 0\n      ? NO_PENDING_USER_INPUTS\n      : derivePendingUserInputs(pendingRequests.userInputs);\n",
      "  const pendingUserInputs = usePickedFirst(\n    pendingRequests.userInputs.length === 0\n      ? NO_PENDING_USER_INPUTS\n      : derivePendingUserInputs(pendingRequests.userInputs),\n  );\n"))
# The first page is a Mate, not a new thread.
shutil.copy(os.path.join(own, "MateHome.tsx"), SRC + "components/MateHome.tsx")
shutil.copy(os.path.join(own, "MateOnboard.tsx"), SRC + "components/MateOnboard.tsx")
shutil.copy(os.path.join(own, "MateAddProject.tsx"), SRC + "components/MateAddProject.tsx")
edit(SRC + "routes/_chat.index.tsx",
     ("import { NoProjectsHero } from \"../components/NoProjectsHero\";\n",
      "import { MateHome } from \"../components/MateHome\";\nimport { NoProjectsHero } from \"../components/NoProjectsHero\";\n"),
     ("  return <IndexDraftLanding />;\n", "  return MATE_HOME ? <MateHome /> : <IndexDraftLanding />;\n"),
     ("function IndexDraftLanding() {\n", "const MATE_HOME: boolean = true;\n\nfunction IndexDraftLanding() {\n"))
# A Crew's merge, restart and close, which T3 Code has no controls for.
shutil.copy(os.path.join(own, "MateCrewActions.tsx"), SRC + "components/chat/MateCrewActions.tsx")
edit(SRC + "components/chat/ChatHeader.tsx",
     ("import { GuestShareIndicator } from \"./GuestShareControls\";\n",
      "import { GuestShareIndicator } from \"./GuestShareControls\";\nimport { MateCrewActions } from \"./MateCrewActions\";\n"),
     ("      {isServerThread ? <GuestShareIndicator threadRef={activeThreadRef} /> : null}\n",
      "      {isServerThread ? <GuestShareIndicator threadRef={activeThreadRef} /> : null}\n      {isServerThread ? <MateCrewActions threadRef={activeThreadRef} /> : null}\n"))
with open(SRC + "components/chat/ChatHeader.tsx", "a") as f:
    f.write("\n// mate has nothing to do to a thread from its menu.\nconst MATE_THREAD_MENU: boolean = false;\n")

# A new page starts at mate's own first steps (MateHome.tsx), never at T3
# Code's welcome, which offers what mate has not got.
edit(SRC + "routes/__root.tsx",
     ("          enabled={primaryEnvironmentAuthenticated}\n          hostedStatic", "          enabled={false}\n          hostedStatic"))
edit(SRC + "routes/welcome.tsx",
     ("      throw redirect({ to: \"/pair\", replace: true });\n    }\n",
      "      throw redirect({ to: \"/pair\", replace: true });\n    }\n    throw redirect({ to: \"/\", replace: true });\n"))

# What gets a Project and its Mate going: the add-a-Project form, and a word
# over the composer when the Mate is off.
shutil.copy(os.path.join(own, "MateSetup.tsx"), SRC + "components/MateSetup.tsx")
shutil.copy(os.path.join(own, "MateStart.tsx"), SRC + "components/chat/MateStart.tsx")
edit(SRC + "components/ChatView.tsx",
     ('import { ChildThreadApprovals } from "./chat/ChildThreadApprovals";\n',
      'import { ChildThreadApprovals } from "./chat/ChildThreadApprovals";\nimport { isPutAway, MateStart } from "./chat/MateStart";\n'),
     ("                    <ChildThreadApprovals\n",
      "                    <MateStart threadRef={activeThreadRef} composerRef={composerRef} />\n                    <ChildThreadApprovals\n"),
     ('                    <div className="relative">\n                      <ComposerSurface.Shell contextRow=',
      '                    <div className="relative" hidden={isPutAway(threadId)}>\n                      <ComposerSurface.Shell contextRow='))

edit(SRC + "components/chat/MessagesTimeline.tsx",
     ("<T>No messages yet</T>", "Chưa có tin nhắn"),
     ("<T>Send a message to start the conversation.</T>", "Gửi một tin nhắn để bắt đầu."))

# No terminal or details panel. The right panel is for a Crew's diff and the
# files an agent names: its button opens the diff, and a Mate, which has no
# checkout, gets one once a file is open there.
edit(SRC + "rightPanelStore.ts",
     ("  const visibility = selectThreadPanelVisibility(byThreadKey, ref);\n",
      "  if (!MATE_THREAD_DETAILS) return false;\n  const visibility = selectThreadPanelVisibility(byThreadKey, ref);\n"))
with open(SRC + "rightPanelStore.ts", "a") as f:
    f.write("\n// It would show on its own beside a wide chat.\nconst MATE_THREAD_DETAILS: boolean = false;\n")
edit(SRC + "components/chat/PanelLayoutControls.tsx",
     ("{showThreadPanelControl ? threadPanelControl : null}", "{MATE_PANELS && showThreadPanelControl ? threadPanelControl : null}"),
     ("{showTerminalControl ? (", "{MATE_PANELS && showTerminalControl ? ("),
     ("{showRightPanelControl ? (", "{showRightPanelControl && rightPanelAvailable ? ("))
with open(SRC + "components/chat/PanelLayoutControls.tsx", "a") as f:
    f.write("\nconst MATE_PANELS: boolean = false;\n")
edit(SRC + "components/ChatView.tsx",
     ("    rightPanelAvailable: activeProject !== null,\n",
      "    rightPanelAvailable: activeThreadWorktreePath !== null || rightPanelState.surfaces.length > 0,\n"))
edit(SRC + "components/chat/useRightPanelActions.ts",
     ("    useRightPanelStore.getState().toggleVisibility(activeThreadRef, view !== window);\n",
      """    if (selectThreadRightPanelState(useRightPanelStore.getState().byThreadKey, activeThreadRef).surfaces.length === 0) {
      addDiffSurface();
      return;
    }
    useRightPanelStore.getState().toggleVisibility(activeThreadRef, view !== window);
"""))
edit(SRC + "components/RightPanelTabs.tsx",
     ("  ] as const;\n\n  type SurfaceAction", "  ].filter((action) => action.label === \"Diff\" || action.label === \"Files\");\n\n  type SurfaceAction"),
     ("  ] as const;\n  const canAddSurface", "  ].filter((action) => action.available && (action.label === \"Diff\" || action.label === \"Files\"));\n  const canAddSurface"))
# A file is for reading: no editor to open it in, and no edits to keep.
edit(SRC + "components/files/FilePreviewPanel.tsx",
     ("          {absolutePath &&\n          (environmentId === primaryEnvironmentId ||", "          {MATE_EDITORS && absolutePath &&\n          (environmentId === primaryEnvironmentId ||"),
     ("{relativePath && !attachment && !isHostFile && !canWriteFiles &&", "{MATE_EDITORS && relativePath && !attachment && !isHostFile && !canWriteFiles &&"),
     ("getLocalStorageItem(FILE_EXPLORER_STORAGE_KEY, Schema.Boolean) ?? true", "getLocalStorageItem(FILE_EXPLORER_STORAGE_KEY, Schema.Boolean) ?? false"))
with open(SRC + "components/files/FilePreviewPanel.tsx", "a") as f:
    f.write("\nconst MATE_EDITORS: boolean = false;\n")
edit(SRC + "components/ChatMarkdown.tsx",
     ("  const canUseShellActions =\n    canOperateHost &&\n", "  const canUseShellActions =\n    MATE_EDITORS &&\n    canOperateHost &&\n"))
with open(SRC + "components/ChatMarkdown.tsx", "a") as f:
    f.write("\nconst MATE_EDITORS: boolean = false;\n")
# A Crew's branch is measured against the default branch, no other.
cut(SRC + "components/DiffPanel.tsx", "            <Combobox\n              items={baseRefItems}", "            </Combobox>\n",
    """            <span dir="ltr" className="min-w-0 truncate">
              {comparisonBaseRef}
            </span>
""")

# The composer: an agent's model is mate's to set, so it is named, not picked,
# and nothing completes a "/", "@" or "$".
edit(SRC + "components/chat/ComposerControlsBar.tsx",
     ("      {composerModelPicker}\n", """      {MATE_PICKS_MODEL ? (
        composerModelPicker
      ) : activeThreadModelSelection && activeThreadModelSelection.model !== "default" ? (
        <span className="truncate px-2 text-xs text-muted-foreground">
          {activeThreadModelSelection.model}
        </span>
      ) : null}
"""))
with open(SRC + "components/chat/ComposerControlsBar.tsx", "a") as f:
    f.write("\nconst MATE_PICKS_MODEL: boolean = false;\n")
edit(SRC + "composerPlaceholder.ts", ("Ask anything. @ files, $ skills, / commands", "Nhắn cho agent"))
edit("packages/shared/src/composerTrigger.ts",
     ("): ComposerTrigger | null {\n  const cursor = clampCursor(text, cursorInput);\n  const wsCheck = isWhitespaceChar ?? isWhitespace;",
      "): ComposerTrigger | null {\n  if (!MATE_COMPLETES) return null;\n  const cursor = clampCursor(text, cursorInput);\n  const wsCheck = isWhitespaceChar ?? isWhitespace;"))
with open("packages/shared/src/composerTrigger.ts", "a") as f:
    f.write("\nconst MATE_COMPLETES: boolean = false;\n")

# Files and folders go with a message (internal/webapp/uploads.go). A folder is
# picked through the Mac app; a page is not told the path of one dropped on it.
edit(SRC + "components/chat/ChatComposer.tsx",
     ("  const pickFolder = window.desktopBridge?.pickFolder;\n", "  const pickFolder = composerFolderPicker();\n"),
     ("gt`Type the folder path with @ instead.`", '"Dùng nút đính kèm để chọn thư mục."'),
     ("gt`Couldn't get the path of \"${{ name: folder.name }}\"`", '`Chưa lấy được đường dẫn của "${folder.name}"`'))
with open(SRC + "components/chat/ChatComposer.tsx") as f:
    text = f.read()
with open(SRC + "components/chat/ChatComposer.tsx", "w") as f:
    f.write('import { composerFolderPicker } from "../MateSetup";\n' + text)
edit(SRC + "components/chat/ComposerAttachmentStrip.tsx",
     ("aria-label={gt`Attach files`}", 'aria-label="Đính kèm file"'),
     ("<T>Attach files</T>", "Đính kèm file"),
     ("gt`Attach files or a folder`", '"Đính kèm file hoặc thư mục"'),
     ('<T context="attach menu item, opens a file picker">Files…</T>', "File…"),
     ('<T context="attach menu item, opens a folder picker">Folder…</T>', "Thư mục…"))
edit(SRC + "components/chat/TimelineOverlays.tsx", ("<T>Drop files to attach</T>", "Thả file vào đây để đính kèm"))

# The name, wherever the page says it. Not storage keys or package names,
# which are written t3code.
for root, _, names in [step for top in (SRC, "packages/client-runtime/src", "packages/shared/src") for step in os.walk(top)]:
    for name in names:
        if re.search(r"\.tsx?$", name) and ".test." not in name:
            path = os.path.join(root, name)
            with open(path) as f:
                text = f.read()
            if "T3 Code" in text:
                with open(path, "w") as f:
                    f.write(text.replace("T3 Code", "mate"))
for path in (WEB + "index.html", WEB + "public/manifest.webmanifest", WEB + "vite.config.ts"):
    with open(path) as f:
        text = f.read()
    with open(path, "w") as f:
        f.write(text.replace("T3 Code", "mate"))
