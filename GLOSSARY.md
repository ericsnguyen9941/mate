# Mate

Ngôn ngữ dùng để điều phối công việc trong một workspace.

Mỗi thuật ngữ có dòng _Trong code_ chỉ một file hoặc identifier dùng từ đó, để tìm nhanh trong code. Bản đồ kiến trúc nằm ở [docs/architecture.md](docs/architecture.md).

## Language

### Người và agent

**Captain**:
Người điều hành workspace: giao việc cho Mate, trả lời câu hỏi và duyệt kết quả.
_Avoid_: user, operator
_Trong code_: `brief.Deciders`; `store.SourceUser` là dòng của captain trong `sent.log`

**Mate**:
Agent điều phối của một Project: nhận việc từ captain, giao cho Crew và xét kết quả Crew bàn giao. Mỗi Project có đúng một Mate. Nhóm lệnh của nó là `mate mate-agent` (CON-251); `mate mate` là tên cũ, vẫn chạy nhưng không hiện trong usage; code, doc và lời gợi ý mới không viết `mate mate …`.
_Trong code_: `harness.RoleMate`; `internal/spawn` khởi động và dừng Mate

**Headless**:
Cách chạy duy nhất của agent Mate: không có TUI của harness, mỗi tin nhắn là một lần `claude -p`. Các lượt chạy trong host của Mate (`mate mate-agent host`), một process nền riêng, không có terminal. Socket `host.sock` của host cho biết Mate còn sống hay không. REPL chỉ là một client của host. `mate.mode: pane` là kiểu của mate bản cũ (TUI của Claude Code trong pane Herdr): đọc vẫn hiểu, start thì chạy headless và nói một dòng. Từ CON-236 Mate chỉ chạy trên harness có headless turns, tức Claude Code; Codex và agy chỉ chạy Crew.
_Avoid_: dùng "headless" cho mate core hay cho bất kỳ process nào khác
_Trong code_: `spawn.ModeHeadless`; `internal/matehost`; `store.MateHosted`, `store.MateInPane` (ghi chép của bản cũ)

**Crew**:
Agent thực thi một phần việc do Mate giao. Vòng đời Crew tách khỏi trạng thái việc mà công cụ theo dõi task của project ghi. Crew chạy trong pane Herdr hoặc trong Crew host, tùy Crew runner.

**Jev**:
Mô hình ngoài (TypeSafe) mà mate hỏi để gọi tên điều một pane đang hiện, khi bộ đọc fixture không đọc ra. Lời Jev chỉ là gợi ý, không tự cho phép hành động nào.
_Trong code_: `internal/screen/jev`; `notice.Model`

### Việc và bàn giao

**Project**:
Một đơn vị công việc sở hữu các repo, một Mate và kế hoạch thực hiện.

**Ship**:
Loại task mặc định: Crew đổi repo và giao thay đổi đó.
_Trong code_: `brief.Ship`; `store.WorkflowRoleShip`

**Scout**:
Loại task mà Crew trả kiến thức trong một report, không đổi repo.
_Trong code_: `brief.Scout`; `store.Workspace.CrewIsScout`

**Hand-back**:
Lúc Crew dừng ở trạng thái chờ Mate và giao kết quả cho Mate xét, kèm bản Crew tự kể các kiểm tra nghiệm thu.
_Avoid_: handoff, báo cáo xong
_Trong code_: `crewstate.StateWaitMate`; `store.Workspace.CrewHandback`

**Lane**:
Tài nguyên máy mà các Crew của một repo tranh nhau, do captain đặt tên (ví dụ chỗ build iOS). Crew giữ lane khi vừa spawn hoặc đang làm.
_Trong code_: `store.RepoConfig.Lane`; `spawn.MetaLane`; `cmd/mate/lanes.go`

**Work** (bảng trực):
Bảng việc Mate công bố cho captain: việc captain giao và việc Mate đề xuất, mỗi dòng đang làm, đang chờ hay đã xong. Là thông báo, không phải câu hỏi.
_Avoid_: duty (code không dùng từ này)
_Trong code_: `matehost.Work`; lệnh `mate work`

### Trao đổi giữa captain, Mate và Crew

**News**:
Một câu hỏi Mate mở cho captain và chờ captain trả lời. Điều captain chỉ cần biết thì không là news.
_Avoid_: notification, thông báo
_Trong code_: `matehost.News`; lệnh `mate news`

**Topic**:
Một news nhìn như một cuộc nói chuyện nhỏ giữa captain và Mate; mỗi topic đúng một câu hỏi. Captain có thể mở phiên topic, một bản sao chỉ đọc của phiên Mate, để bàn trước khi trả lời.
_Trong code_: `matehost.TopicsDir`; `internal/matehost/session.go`

**Box**:
Hộp thư của một Project: dòng trạng thái của Crew, các dòng đã gửi vào agent và sự cố observer thấy, xếp theo thời gian.
_Trong code_: `internal/box`; `query.BoxView`

**Outbox**:
Hàng đợi mọi dòng mate tự gõ vào Mate (assign, digest, stow, tin PR), giao lần lượt từng dòng khi Mate rảnh.
_Trong code_: `internal/outbox`; `store.OutboxItem`

**Wake**:
Lần đọc Mate làm khi bị đánh thức: mọi việc đang mở, các dòng trạng thái mới và trạng thái từng Crew, gom trong một lần.
_Trong code_: `internal/wake` (`wake.Render`); `store.Workspace.ReadWakeCursor`

**Stow**:
Lời mate nhắc Mate ghi lại những gì chỉ có trong hội thoại, ngay trước khi Mate bị restart hay đổi phiên.
_Trong code_: `memory.StowLine`; `outbox.Sender.Stow`

**Settle**:
Bước ngay sau khi một agent khởi động: trả lời các hộp thoại khởi động của harness cho tới khi pane sẵn sàng nhận lệnh. Crew direct không có pane nên không có bước này: spawn chờ agent nhận brief.
_Avoid_: dùng "settle" cho việc outbox đánh dấu một dòng đã giao
_Trong code_: `spawn.Settlement`; `settleStartupPrompt` (`internal/spawn/settle.go`)

### Process

**Mate core**:
Process lõi của một workspace: chạy engine (observer, outbox, auto, recovery, Office/City, notification) mà không cần UI nào mở. Console, Office và City là vỏ của nó. Từ CON-214 console không chạy engine: nó là client của core qua `.mate/core.sock`, và bật core khi chưa có.
_Avoid_: headless (chữ đó chỉ kiểu chạy của Mate)
_Trong code_: `core.Engine` (`internal/core`)

**TUI của Mate** (cờ TUI):
Lúc session của một Mate được mở trong TUI gốc của harness (`mate mate-agent tui`, hoặc script `tui` trong thư mục của Mate, chạy ở terminal nào cũng được). Trong lúc đó host của Mate đó không chạy lượt nào, và Office, Agent City, console chỉ được xem; cờ là của cả workspace và tắt khi TUI tắt.
_Avoid_: dùng "TUI" cho console hay REPL của mate
_Trong code_: `store.TUIHolder` (`.mate/tui.lock`); `query.TUIStatus`; `matehost.RunTUI`; `coreapi.ErrTUI`

**Crew runner**:
Nơi agent của một Crew chạy: `herdr`, mặc định, là TUI của harness trong một pane Herdr; `direct` là một Crew host, không có terminal. Đặt cho cả workspace bằng `mate crew runner [herdr|direct]`; Project nào cần khác thì `mate project crew-runner <project> [herdr|direct|workspace]` (`workspace` là bỏ khoá riêng). Chỉ áp cho Crew spawn sau đó; mỗi Crew giữ kiểu của nó tới khi đóng. Harness chưa chạy được direct vẫn chạy trong pane. Crew trên node luôn là `direct`, không theo khoá nào.
_Avoid_: gọi Crew direct là headless (chữ đó chỉ kiểu chạy của Mate)
_Trong code_: `store.CrewRunnerHerdr`, `store.CrewRunnerDirect`; `runner=direct` trong meta của Crew (`store.CrewDirect`), không có key là Herdr

**Crew host**:
Process nền riêng của một Crew direct (`mate crew host`), chạy trên máy giữ worktree của Crew: giữ stdin và stdout của agent, nhận dòng gửi cho Crew kể cả khi agent đang bận, và trả lời trên `host.sock` trong thư mục của Crew. Sống qua lúc core hay console tắt; agent kết thúc thì host kết thúc. Khác host của Mate headless.
_Trong code_: `internal/crewhost`; `hostRunner` (`internal/spawn/crew_direct.go`)

**Hub**:
Máy giữ workspace chính của một cụm: Mate, core, review và merge đều ở đây. Hub gọi sang node qua SSH, node không gọi ngược.
_Trong code_: `store.WorkspaceConfig.Cluster`; `internal/node`

**Node**:
Máy khác chạy Crew hộ hub, bằng một workspace và một core riêng, không có Mate. Crew ở đó luôn chạy trong Crew host và do core của node trông; hub chỉ giữ bản sao hồ sơ và nhánh của từng Crew.
_Avoid_: remote, worker
_Trong code_: `store.NodeConfig`; `node=` trong meta của Crew (`store.MetaNode`); lệnh `mate node`

### Công cụ

**Tool**:
Chương trình ngoài mate mà console gắn phím và CLI bọc; dữ liệu của nó nằm trong thư mục project, không phải state của mate.
