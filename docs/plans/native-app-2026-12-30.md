# Bỏ Herdr, làm app native

- Ngày: 2026-12-30.
- Trạng thái: đang làm đợt 1 ở nhánh `feat/crew-host`. Captain đổi ngày 30/12: làm core trước, UI sau. Mục 7 còn chờ chốt.
- Baseline đã đọc: `main` 349920b.
- Bản mẫu UI: https://claude.ai/artifact/2s3mUfZbrwsLocY8Xyibe4 (bản 2, captain chưa duyệt).
- Bằng chứng kỹ thuật: [agent-data-channel-2026-12-30.md](../research/agent-data-channel-2026-12-30.md). Câu nào trong kế hoạch chưa được thử có ghi **chưa thử**.

## 1. Kết quả muốn có

Captain mở một app, làm mọi việc với Mate và Crew trong đó. Máy không cần cài Herdr. Tắt app, khởi động lại core hay cài bản mate mới đều không cắt ngang Crew đang chạy.

Phần giữ nguyên: core, worktree, brief, `.status`, hand-back, review, merge, cách đếm token từ transcript, Office và City. Mate cũng gần như không đổi, vì từ CON-225 Mate headless đã chạy ngoài Herdr.

## 2. Kiến trúc đích

```
App ──────────┐
Trình duyệt ──┼─► mate core ─┬─► tiến trình giữ Mate ─► claude -p          (đã có)
Điện thoại ───┘              └─► tiến trình giữ Crew ─► claude / codex / agy (mới)
```

- **App chỉ là vỏ.** Core phục vụ trang UI, như đang phục vụ Office và City. App là cửa sổ chứa trang đó, thêm biểu tượng Dock và thông báo. Cùng một trang mở được bằng trình duyệt.
- **Mỗi Crew có một tiến trình giữ.** Nó chạy CLI của agent ở chế độ dữ liệu (JSON qua stdin/stdout), sống tách khỏi core và nói chuyện với core qua một socket trong thư mục của Crew. Mate headless đang chạy đúng kiểu này (`internal/matehost`, `internal/spawn/hostproc.go`).
- **Vẫn là Go.** Ba phần nặng nhất là core, tiến trình giữ và cách nối agent đều có sẵn nền bằng Go. Viết lại bằng Rust không gỡ được Herdr sớm hơn.

## 3. Herdr đang làm gì, thay bằng gì

| Việc | Hôm nay | Sau này |
| -- | -- | -- |
| Giữ agent sống khi core tắt | Herdr server | Tiến trình giữ Crew |
| Cho agent môi trường shell của captain (PATH, nvm…) | Shell trong pane đọc profile | Core lấy môi trường từ login shell một lần, truyền cho tiến trình giữ |
| Khởi động | Mở tab, đọc màn hình, bấm qua các hộp thoại trust, update, hook, bypass | Chạy CLI ở chế độ dữ liệu, gửi brief như một tin nhắn |
| Gửi lời cho Crew | Gõ vào ô nhập, Enter, đọc lại màn hình (`internal/send`) | Gửi một tin, agent xác nhận đã nhận |
| Biết Crew đang làm gì | Đọc màn hình, đoán một trong 15 `PaneState`, chỗ khó hỏi Jev | Agent tự báo: bắt đầu lượt, hết lượt, lỗi đăng nhập, hết hạn mức, thoát |
| Dừng | Đóng tab | Lệnh dừng của agent, rồi tắt cả nhóm tiến trình |
| Khôi phục sau khi máy khởi động lại | `internal/recovery` mở lại tab | `internal/recovery` mở lại tiến trình giữ, nối tiếp phiên cũ |
| Captain nhìn vào Crew | Mở pane | Trang của Crew trong app |
| Captain gõ lệnh trong worktree | Pane shell | Ngăn kéo Terminal trong app |

Hai thứ sẽ mất:

- Mở thẳng giao diện Claude Code hay Codex của một Crew đang chạy. Thay bằng trang Crew, có ô nhắn thẳng.
- Crew mở sẵn trong Herdr không chuyển sang kiểu mới giữa chừng. Crew nào chạy kiểu nào thì giữ kiểu đó tới khi đóng.

## 4. Chia đợt

Thứ tự agent theo số Crew đã mở từ 30/11 ở workspace của captain: Claude 497, Codex 201, agy 5, pi 0, grok 0.

### Đợt 1. Crew Claude chạy không cần Herdr

Bắt đầu bằng phép thử trên Claude với cấu hình thật của dự án. Trượt ở đâu thì sửa kế hoạch ở đó trước khi viết code trong mate:

1. Khởi động lại core, cài đè binary mới: Crew vẫn chạy, core nối lại được, không mất tin.
2. MCP, hook, skill, `CLAUDE.md` của repo có đủ như khi chạy trong pane; không còn hộp thoại nào chờ bấm.
3. Phiên dài qua vài lần nén context; lệnh chạy nền còn sống sau khi hết lượt.
4. Hết hạn mức, hết đăng nhập: agent báo ra sao.

| PR | Nội dung |
| -- | -- |
| 1.1 | Hợp đồng nối agent trong `internal/harness` (mục 5) và phần nối Claude |
| 1.2 | Tiến trình giữ Crew: lệnh ẩn `mate crew host`, socket, khoá, log, nhớ tin chưa giao |
| 1.3 | Mở, dừng, mở lại, khôi phục Crew qua tiến trình giữ (`internal/spawn`, `internal/recovery`) |
| 1.4 | Theo dõi và gửi lời theo sự kiện thay cho màn hình: `internal/watch` và ba lệnh Mate đang dùng, `mate send`, `mate peek`, `mate state`. Tên lệnh giữ nguyên để skill của Mate không phải đổi. Trang Crew hiện lời ngay khi agent đang nói |

Bật bằng một khoá trong `project.yaml`, ví dụ `crew_runner: direct`. Mặc định vẫn là Herdr. `.meta` của Crew ghi nó chạy kiểu nào.

**Xong khi:** `weborderbanh` chạy 30 Crew rồi `mihuv2` chạy 100 Crew kiểu mới, trong đó có lần cài mate mới giữa lúc Crew đang làm; không Crew nào mất phiên, token khớp transcript.
**Lùi:** đổi khoá về `herdr`, Crew mở sau đó chạy kiểu cũ.

### Đợt 2. Codex, rồi agy

- 2.1 Codex qua `codex app-server`. Sau khi dừng phải dọn lệnh con còn chạy, bằng một API Codex còn ghi là thử nghiệm; nếu API đó mất thì tắt cả nhóm tiến trình rồi mở lại phiên.
- 2.2 agy qua `agy acp`. Chen lời tạo hai lần báo hết lượt, phải gộp lại.
- pi và grok: xem mục 7.

**Xong khi:** 50 Crew Codex và 5 Crew agy thật, cùng tiêu chí đợt 1.
**Lùi:** khoá `crew_runner` nhận thêm giá trị theo từng agent, nên lùi riêng Codex được.

### Đợt 3. App thật

UI chỉ gọi core, nên nếu không thích UI thì sửa mà không đụng tới Crew.

| PR | Nội dung | Đã có sẵn | Phải thêm |
| -- | -- | -- | -- |
| 3.1 | Trang `/app/`: danh sách bên trái, nói chuyện với Mate, câu hỏi chờ anh | API workspace, chat, news, actions; code chat của Office và City | Trang mới, dùng JS thuần như City, không thêm bước build |
| 3.2 | Trang Crew: lời Crew, các bước gập lại, file đổi, diff, nhắn thẳng, dừng, mở lại, merge | Lượt, bước, diff, nút dừng/mở lại/merge; hành động `reply` trong core | API đọc **lời Crew** từ transcript (timeline chỉ giữ bước, không giữ lời); nút `reply` trên trang |
| 3.3 | Thêm dự án, bật/tắt Mate, công tắc tự chạy, theme sáng và tối | Các hành động này đều có trong core | Giao diện |
| 3.4 | Vỏ app: cửa sổ, Dock, thông báo bấm vào ra đúng việc, tự bật core nếu chưa chạy | `mate core start`, thông báo | App riêng; lấy PATH từ login shell, vì app mở từ Dock không có PATH của nvm |
| 3.5 | Ngăn kéo Terminal trong worktree | Thư viện pty đã có trong `go.mod`, đang dùng cho Herdr và test | Kênh byte hai chiều, bộ vẽ terminal |

Trước PR 3.1 em thử vỏ app trong một repo tạm, vì chọn sai thì mất công nhất: trang nhận dữ liệu liên tục qua socket của core, gõ Telex rồi Enter không gửi nhầm chữ dở, terminal chạy được vim.

**Xong khi:** captain làm trọn một ngày, từ giao việc tới merge, không mở console.
**Lùi:** đóng app, dùng console như cũ.

### Đợt 4. Gỡ Herdr

- 4.1 Đổi mặc định sang kiểu mới, báo cho dự án nào còn đặt `herdr`.
- 4.2 Máy phụ (cluster): node chạy mate đầy đủ nên dùng lại tiến trình giữ. Cần thêm đường đưa lời Crew từ node về hub.
- 4.3 Bỏ console và REPL trong terminal, cùng phần chia pane WezTerm và Ghostty (`internal/host`), nếu captain đồng ý ở mục 7.
- 4.4 Xoá `internal/runtime`, `internal/screen`, `internal/send`, `internal/panerun`, kiểu Mate chạy trong pane (không Mate nào đang dùng), phần hộp thoại khởi động trong `internal/harness`. Riêng bốn package đầu khoảng 9.000 dòng code và 12.000 dòng test. Client Jev dùng cho việc khác thì dời ra, không xoá.
- 4.5 Sửa `docs/install.md`, `docs/architecture.md`, `GLOSSARY.md`.

**Xong khi:** gỡ Herdr khỏi máy, `make check` và các test live đều qua, một ngày làm việc bình thường không lỗi.
**Lùi:** bản mate trước 4.4. Vì vậy 4.4 là PR riêng, làm sau khi 4.1 đã chạy hai tuần.

Mỗi đợt xong thì cài binary và dừng lại cho captain xem. Đợt 3 không chờ đợt 2 xong hẳn, chỉ cần Crew Claude đã chạy ổn.

## 5. Hợp đồng nối agent

Mỗi agent chỉ phải làm được chừng này, phần còn lại của mate không biết agent nào đang chạy:

- **Lệnh:** mở phiên mới hoặc nối phiên cũ, gửi lời (kể cả khi đang làm), dừng lượt, đóng.
- **Sự kiện:** bắt đầu lượt, lời nói, bắt đầu và xong một bước, hết lượt, cần captain (đăng nhập, hết hạn mức, agent tự hỏi), thoát.

"Dừng lượt" chỉ được báo xong khi lệnh con cũng đã dừng.

Crew vẫn chạy không hỏi quyền, theo quyết định của captain ngày 14/09. Nhờ vậy ba chỗ phiền khi thử (agy dừng luôn khi bị từ chối, pi cần extension, hộp thoại quyền trong app) chưa phải làm.

Token vẫn đếm từ transcript như nay. Không lấy số từ luồng sự kiện, để chỉ có một nguồn.

## 6. Rủi ro

| Rủi ro | Cách giữ |
| -- | -- |
| Tiến trình giữ Crew là phần mới nhất và **chưa thử** | Phép thử đầu đợt 1, trước khi bật cho dự án nào |
| CLI đổi định dạng dữ liệu khi lên bản | Test live cho từng agent, như test màn hình bây giờ. Định dạng dữ liệu ít đổi hơn màn hình là suy đoán, chưa có số đo |
| Terminal lộ ra mạng LAN | Dashboard đang nghe cả LAN và không có đăng nhập. Terminal chỉ đi qua socket của core trên máy này, không bao giờ qua cổng TCP. Nhắn Crew từ điện thoại thì được, như đang nhắn Mate |
| Tiến trình giữ bản cũ nói chuyện với core bản mới | Giao thức có số phiên bản; core đọc được bản liền trước |
| Đường dẫn socket quá dài | macOS cho 103 ký tự; dài nhất ở workspace hiện nay là 91. Quá thì từ chối mở Crew với lý do rõ |
| Hai cách chạy song song làm code rối ở đợt 1 và 2 | Chỉ rẽ nhánh ở `internal/spawn`, `internal/watch` và chỗ gửi lời; đợt 4 xoá nhánh cũ |

## 7. Captain cần chốt

1. **Bản mẫu UI** đã được chưa? PR 3.1 dựng đúng theo nó.
2. **Vỏ app.** Đề xuất: cửa sổ native chứa trang web, làm bằng Wails 3.2.0 (Go, dùng WebKit của macOS). T3 Code cũng là trang web trong vỏ Electron. Được thêm: cùng một giao diện dùng cho trình duyệt và điện thoại, vỏ mỏng nên đổi được. Viết hẳn bằng SwiftUI thì mượt hơn trên macOS nhưng phải làm UI hai lần.
3. **pi và grok.** Một tháng qua không có Crew nào. Đề xuất: không chuyển, gỡ cùng Herdr. grok cũng chưa được thử kênh dữ liệu.
4. **Console trong terminal.** Đề xuất: giữ tới hết đợt 3, gỡ ở đợt 4.

## 8. Không làm trong kế hoạch này

Workflow software 24h, app cho iPhone, ký và phát hành app cho người khác, hộp thoại xin quyền, đổi cách Mate chạy.
