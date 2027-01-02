# Chạy agent qua kênh dữ liệu thay terminal: kết quả thử 30/12/2026

Câu hỏi: nếu bỏ Herdr, mate có thể điều khiển Claude, Codex, agy và pi bằng kênh dữ liệu (JSON theo dòng qua stdin/stdout) như T3 Code không?

**Trả lời: được cả bốn.** Có hai việc mate phải tự lo: giữ agent sống khi app khởi động lại, và dọn lệnh con của Codex sau khi dừng.

Phiên bản: Claude Code 2.1.352, Codex 0.180.0, agy 1.5.32 (ACP server 1.6.6), pi 1.6.0. Mỗi agent chạy trong một repo git tạm. Kết quả được kiểm bằng file trên đĩa và tiến trình thật, không theo lời agent.

## Kết quả

| Phép thử | Claude | Codex | agy | pi |
|---|---|---|---|---|
| Giao việc, tạo đúng file | đạt | đạt | đạt | đạt |
| Từ chối một lệnh, lệnh không chạy | đạt | đạt | đạt, nhưng lượt dừng ngay và không nói gì | đạt, cần extension |
| Cho phép một lệnh | đạt | đạt | đạt | đạt, cần extension |
| Chen lời giữa chừng, bỏ 4 trên 5 bước còn lại | đạt | đạt | đạt | đạt |
| Dừng giữa lệnh, rồi nói tiếp được | đạt | **lệnh con vẫn chạy** | đạt | đạt |
| `kill -9` rồi mở lại, còn nhớ hội thoại | đạt | đạt | đạt | đạt |
| Token khớp bộ đọc transcript của mate | khớp, 155.223 | khớp, 90.996 | khớp, 111.299 | khớp, 52.406 |

Giao việc, quyền, mở lại phiên: hai lượt. Chen lời, dừng: ba lượt. Token: đối chiếu một phiên mỗi agent.

## App chết giữa chừng

Tiến trình điều khiển bị `kill -9` khi agent đang chạy một lệnh 12 giây (một lượt mỗi agent):

| | Claude | Codex | agy | pi |
|---|---|---|---|---|
| Agent thoát sau | 14,6 giây | 1,7 giây | 1,0 giây | 0,2 giây |
| Lệnh đang chạy | chạy hết | bị cắt | bị cắt | bị cắt |
| Mở lại, còn nhớ | có | có | có | có |

Hôm nay Herdr giữ agent sống khi core khởi động lại. Bỏ Herdr mà core nối thẳng vào agent thì mỗi lần cài bản mate mới sẽ cắt ngang mọi Crew. Cần một tiến trình nhỏ giữ mỗi agent, tách khỏi app và core. Phần này chưa thử.

## Cách gọi

- **Claude:** `claude -p --input-format stream-json --output-format stream-json --verbose --permission-prompt-tool stdio`. Chen lời là gửi thêm một tin `user`. Dừng là `control_request` kiểu `interrupt`. Xin quyền là `control_request` kiểu `can_use_tool`. Mở lại bằng `--resume <id>`.
- **Codex:** `codex app-server`, gọi `thread/start`, `turn/start`, `turn/steer`, `turn/interrupt`, `thread/resume`. Sau `turn/interrupt` phải gọi thêm `thread/backgroundTerminals/clean`, là API thử nghiệm (`experimentalApi: true`). Codex tự thêm mỗi thư mục làm việc vào `~/.codex/config.toml` dưới dạng `trusted`.
- **agy:** `agy acp`, gọi `session/new`, `session/prompt`, `session/cancel`, `session/load`. Chen lời là gửi thêm một `session/prompt`, nên có hai lần báo hết lượt. Từ chối quyền thì lượt kết thúc luôn, muốn agent làm tiếp phải nhắn thêm.
- **pi:** `pi --mode rpc`, lệnh `prompt`, `steer`, `abort`, `get_state`; hết việc là `agent_settled`. pi không có sẵn cơ chế xin quyền, phải nạp một extension nhỏ gọi `ctx.ui.confirm`.

## Chưa thử

- Phiên dài và nén context.
- MCP, hook và skill. Claude chạy với `--safe-mode`, tức tắt các phần này.
- Câu hỏi có lựa chọn do agent tự hỏi.
- Model lớn. Lần thử dùng Claude haiku, Codex gpt-6.3-astra mức low, pi deepseek-flash, agy theo model mặc định.
