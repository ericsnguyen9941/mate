# Giao diện app mate: bản đã chốt

- Ngày chốt: 2027-01-01. Captain: "chốt bản này, rồi cho phiên chính điều phối implement".
- Bản vẽ: https://claude.ai/artifact/UfvANQke2G3qWqymFruAbK (chỉ captain mở được), phiên bản `1798779724-0edf`.
- Code đã đối chiếu: `feat/app-ui` 6a4924c, t3code `1a2d9908`. Chưa viết dòng code nào cho bản này.
- Chỗ nào ghi **suy ra** là captain chưa nói riêng: làm theo tài liệu này, gặp vướng thì hỏi lại.

## 1. Kết quả muốn có

1. Danh sách bên trái nhẹ hơn: không còn ô tìm kiếm, và thu gọn được về một dự án.
2. Bấm một icon là biết dự án đang ở đâu, không phải đọc lại chat.
3. Người mới mở app lần đầu là dùng được, không phải gõ lệnh nào.

Màu, chữ, khung chat, thẻ câu hỏi, diff và cài đặt giữ như app hiện tại.

## 2. Các quyết định

| # | Quyết định | Nguồn |
| -- | -- | -- |
| 1 | Bỏ ô tìm kiếm ở danh sách bên trái | Captain: "bỏ ko cần search" |
| 2 | Mỗi dự án có nút chỉ xem dự án đó; bật thì các dự án khác ẩn đi | Captain: "thêm 1 icon toggle, nếu enable cái project này thì cách project khác sẽ bị ẩn đi, kiểu thế, nhìn cho nhẹ thanh sidebar" |
| 3 | Mỗi dự án có icon bảng trực; bấm thì bảng thay vùng chat, bấm lại thì chat hiện ra | Captain: "thêm 1 icon để hiển thị bảng trực cho biết dự án đang ở đâu, các checklist đã xong, các câu hỏi..., ấn vào sẽ hiển thị thay cho vùng chat của mate (toggle để hiện lại)" |
| 4 | Bảng trực có ba phần: Cần trả lời, Đang làm, Đã xong. Việc chờ captain thử nằm trong Đang làm | Captain: "Gộp vào Đang làm" |
| 5 | Khi chỉ xem một dự án, Crew của dự án khác cũng ẩn, và còn một dòng nhỏ "6 dự án khác · 5 đang hỏi" để bấm hiện lại tất cả | Có trong bản vẽ; chốt cùng cả bản |
| 6 | Bình thường phần Crew liệt kê Crew đang mở của mọi dự án, như bây giờ | Có trong bản vẽ; chốt cùng cả bản |
| 7 | Onboard ba bước: kiểm tra máy, thêm dự án đầu tiên, Mate tự chạy và chào | Có trong bản vẽ (màn 12 đến 14); captain không góp ý riêng |

Không làm trong bản này: đổi màu hay font, dọn mục thừa trong cài đặt, màn riêng cho Crew đang chạy, terminal trong app.

## 3. Màu, chữ, khoảng cách

Dùng token sẵn có của t3code, không chép số dưới đây vào code. Số đo để so khi kiểm tra.

| Thứ | Nền tối | Nền sáng |
| -- | -- | -- |
| Nền trang / danh sách | `#000000` / `#000000` | `#fcfcfc` / `#fafafa` |
| Chữ chính / chữ phụ | `#f5f5f5` / `#a1a1a1` | `#18181b` / `#71717b` |
| Hàng đang mở | `rgba(237,246,246,.11)` | `#ffffff` |
| Icon đang bật | nền `rgba(255,255,255,.16)` | nền `rgba(0,0,0,.09)` |
| Đường kẻ trong bảng | `rgba(255,255,255,.05)` | `rgba(0,0,0,.05)` |
| "Input" và số ở Cần trả lời | `#a3b3ff` | `#4f39f6` |
| Nút chính | `#346bf1` | `#346bf1` |
| Ngôi sao mate | `#e77859` | `#e77859` |

- Chữ: font hệ thống. Nội dung 14px, chữ phụ 12 đến 13px. Tên hàng và tiêu đề đậm 500 đến 600.
- Danh sách rộng 256px. Hàng dự án cao 32px, bo 6px. Icon trong hàng 24×24px, hình 14px.
- Bảng trực: cột giữa rộng tối đa 736px, cùng cột với chat. Hàng việc cao 52px, hàng câu hỏi 44px, các phần cách nhau 18px.

## 4. Từng màn

### 4.1 Danh sách bên trái (màn 1 đến 6, 4b)

- Hàng dự án, từ trái sang: biểu tượng, tên, icon bảng trực, icon chỉ xem, trạng thái. Tên dài thì cắt, không đẩy icon hay trạng thái ra ngoài.
- Hai icon hiện khi rê chuột hoặc focus bằng bàn phím. Ở dự án đang mở thì luôn hiện. Đang bật thì có nền sáng. Máy không có hover thì luôn hiện (**suy ra**).
- Chỉ có một dự án thì bỏ icon chỉ xem. Icon bảng trực vẫn giữ (**suy ra**: bản vẽ đang bỏ cả hai).
- Hình: lucide `ListChecks` cho bảng trực, `Focus` cho chỉ xem. Cả hai là `button` có `aria-pressed` và tên đọc được, ví dụ "Bảng trực của shop".

**Chỉ xem một dự án:**

- Danh sách còn một hàng dự án, dòng "N dự án khác · M đang hỏi" và Crew của dự án đó. Số cạnh chữ "Dự án" ẩn đi, số Crew đếm theo phần đang hiện. M bằng 0 thì bỏ vế sau.
- Bấm icon lần nữa, hoặc bấm dòng "N dự án khác", thì hiện lại tất cả.
- App nhớ lựa chọn này qua lần mở sau. Dự án bị gỡ khỏi workspace thì tự tắt (**suy ra**).

### 4.2 Bảng trực (màn 1b)

- Đầu trang: "tên dự án / Bảng trực". Góc phải có nút "Về chat", hoặc "Về Crew" nếu trước đó đang mở một Crew.
- Bấm icon của dự án chưa mở thì mở Mate của dự án đó, vào thẳng bảng (**suy ra**).
- Bảng che vùng chat chứ không gỡ nó: chữ đang gõ dở và chỗ đang cuộn phải còn nguyên khi quay lại.

| Phần | Lấy từ | Hiện |
| -- | -- | -- |
| Dòng đầu | Crew đang mở, việc xong gần nhất | "Không có Crew nào đang chạy. Việc xong gần nhất là …, ngày …" |
| Cần trả lời | `News.Owed()` | Tiêu đề và nút "Trả lời" (về chat, ở đúng câu hỏi đó) |
| Đang làm | `Work.Status == working` | Tiêu đề, `Last`, ngày của `At`; 6 hàng đầu |
| Đã xong | `Work.Status == done` | Ô tick, tiêu đề, `Last`, ngày; 3 hàng đầu |

- Mới nhất lên trước. Còn hàng ẩn thì có "Xem thêm N". Phần rỗng thì bỏ cả phần. Cả bảng rỗng thì nói "Mate chưa ghi việc nào."
- Việc `waiting` không lặp lại ở Đang làm, vì câu hỏi nó chờ đã nằm ở Cần trả lời.
- Tick "Đã xong" là `ActionOkayWork`: việc rời khỏi bảng, không hỏi lại. Core giữ cái tick vài giây để hoàn tác (`matehost.UndoDelay`), nên hiện một toast có nút "Hoàn tác" (**suy ra**, bản vẽ chưa có).
- Chữ trong bảng là chữ Mate viết. App không tự đoán loại việc từ chữ.

Số trong bản vẽ được chọn bằng tay: 50 việc đang làm, trong khi dữ liệu thật lúc đó là 51. Làm theo quy tắc trên, không theo con số.

### 4.3 Onboard (màn 12 đến 14)

Hiện giờ người mới kẹt ở ba chỗ (màn 9 đến 11): app bắt chọn thư mục có `.mate`; chưa có dự án thì bảo gõ `mate project add`; có dự án rồi thì nhắn Mate báo "the Mate is not running · start it first" mà không có nút bật.

1. **Kiểm tra máy.** Bốn dòng: Claude Code, Codex, GitHub, git. Mỗi dòng nói dùng để làm gì và đã sẵn sàng chưa.
   - Thiếu đăng nhập thì có nút ngay tại dòng đó.
   - Claude Code và git là bắt buộc. Thiếu Codex vẫn đi tiếp, Crew chạy bằng Claude Code. Thiếu GitHub vẫn đi tiếp, bước 2 bỏ phần repo GitHub (**suy ra**).
   - Thư mục làm việc mặc định là `~/workspace`, app tự tạo; có nút chọn nơi khác.
2. **Dự án đầu tiên.** Một trong ba: repo GitHub của tài khoản, thư mục trên máy, hoặc dự án mới chưa có mã nguồn. Tên dự án điền sẵn theo repo, sửa được.
   - Lấy từ thư mục trên máy thì mate chép một bản vào workspace, thư mục gốc giữ nguyên.
3. **Mate chào.** App bật Mate. Mate nói đã thấy gì trong repo, một Crew bắt đầu đọc mã nguồn, và có ba gợi ý việc đầu tiên. Bấm gợi ý là điền vào ô nhắn, chưa gửi (**suy ra**).

Về sau, dấu **+** cạnh chữ "Dự án" mở lại bước 2. Mate nào đang tắt thì trang của nó có nút "Bật Mate" thay cho câu báo lỗi (**suy ra**, để hết ngõ cụt ở màn 11).

## 5. Làm ở đâu

| Việc | Sửa trang t3code (`scripts/webui/patch.py`) | Phần riêng của mate |
| -- | -- | -- |
| Bỏ tìm kiếm | Bỏ `SidebarGroup` chứa `SidebarThreadHeader` trong `components/Sidebar.tsx`; kiểm phím tắt tìm kiếm không còn trỏ vào ô đã mất | Không |
| Chỉ xem một dự án | Không | `MateSidebar.tsx`, trạng thái nhớ trong trình duyệt |
| Bảng trực | Một chỗ trong `components/ChatView.tsx`: đầu trang và vùng chat nhường chỗ cho bảng | `MateBoard.tsx` mới; `internal/webapp/work.go` mới |
| Onboard, dấu + | `MateHome.tsx` đã được gắn sẵn | Trang onboard mới; `internal/webapp`; `cmd/mate/app.go`; `scripts/macapp/main.swift` |

**Đã có sẵn trong mate:**

- Bảng trực: `matehost.LoadWork`, `matehost.LoadNews`, `ActionOkayWork`, `ActionUndo`.
- Dự án và Mate: `ActionOnboard` (với `workspace` là thêm dự án, với dự án là bật Mate), `ActionStart`, `store.Init`.
- Mate đã được dặn cho một Crew đọc mã nguồn khi `PROJECT.md` còn trống (`assets/mate/AGENTS.md.tmpl`, mục Session start).
- Mẫu cho lời gọi riêng của mate: `internal/webapp/crew.go` cùng `MateCrewActions.tsx`, gồm chặn gọi chéo trang và từ chối khi không có `--act`.

**Còn thiếu:**

- `mate app` đòi có workspace trước khi chạy, và `main.swift` cũng vậy. Bước 1 cần chạy được khi chưa có.
- Tải repo từ URL đang nằm trong `cmd/mate/project_repo_source.go`; `ActionOnboard` chỉ nhận đường dẫn trên máy. Cần chuyển phần tải vào một package dùng chung, đúng luật import ở `docs/architecture.md`.
- Chưa có chỗ nào liệt kê repo GitHub (`gh repo list --json`) hay xem trạng thái đăng nhập Claude và Codex (`claude auth status`, `codex login status`).
- `mate project add` với thư mục trên máy dùng ngay thư mục đó, không chép. Bản vẽ hứa là chép.
- Theo code, Mate chỉ làm việc khi có tin nhắn, nên lời chào cần app gửi một tin đầu tiên. **Chưa thử.**

## 6. Thứ tự làm

Mỗi đợt dùng được ngay và lùi riêng được.

| Đợt | Nội dung | Xong khi |
| -- | -- | -- |
| 1 | Bỏ tìm kiếm, nút chỉ xem một dự án | Trên workspace thật: bật, tắt, mở lại app vẫn nhớ; số đếm đúng; dùng được bằng bàn phím |
| 2 | Bảng trực | Số và chữ khớp `mate work list` và `mate news list`; quay lại chat không mất chữ gõ dở; tick và hoàn tác đúng, thử trên workspace nháp |
| 3a | Nút "Bật Mate", dấu + thêm dự án từ thư mục trên máy hoặc dự án trống | Workspace nháp trống đi tới lúc Mate trả lời mà không gõ lệnh |
| 3b | Kiểm tra máy, tự tạo workspace | Chạy được khi máy chưa có `~/workspace`; thử với từng món thiếu |
| 3c | Lấy repo từ GitHub, lời chào và ba gợi ý | Repo riêng tư tải được; lỗi mạng và lỗi quyền có lời giải thích |

Đợt 1 và 2 cùng sửa `MateSidebar.tsx` nên làm lần lượt. Đợt 3 đụng chỗ khác, chạy song song được sau khi đợt 1 xong.

## 7. Điều cần giữ

- Trang chỉ nghe ở 127.0.0.1. Lời gọi có tác dụng thì đi qua core, và bị từ chối khi chạy không có `--act`.
- Đăng nhập chạy bằng lệnh của chính công cụ đó. App không nhận, không lưu mật khẩu hay khoá.
- Đừng làm core và trang tốn CPU lại như trước: bảng trực đọc file khi file đổi (`read` trong `internal/webapp/server.go`), không lấy thêm snapshot. Đo trên workspace thật trước khi báo xong.
- Core của workspace nháp phải đặt `dashboard.addr` sang cổng khác trong `.mate/console.yaml`, nếu không nó chiếm cổng 7777 của captain.
- Xong đợt nào thì cập nhật dòng App page trong `docs/architecture.md`.
