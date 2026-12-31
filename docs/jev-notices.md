# Thử Jev để đọc notice của agent

Console có action **Explain notice (Jev)** cho Mate và Crew đang có binding active. Chọn agent, bấm `a`, rồi `e`. Kết quả mở trong sheet cuộn được; `Esc` đóng. Action mặc định tắt khi workspace chưa đặt key, và chỉ gọi API khi người dùng chọn action, không gọi theo mỗi lần refresh. Cùng cấu hình này, Jev còn đọc hand-back cho project bật `autoroute` (mục "Hand-back" bên dưới).

## Bật bản thử

Lưu API key trong một file ngoài repo, chỉ user đọc được (`chmod 600`). Không đặt key trong workspace, command line hoặc file commit.

Tính năng bật theo từng workspace, trong `.mate/.env` của workspace đó; console không đọc biến môi trường của process, nên workspace khác không bị bật theo:

```sh
# <workspace>/.mate/.env
MATE_JEV=on
MATE_JEV_API_KEY_FILE=~/.config/mate/jev-trial-api-key
```

`MATE_JEV_API_KEY_FILE` chứa **đường dẫn**, không chứa key; `~/` được mở rộng, đường dẫn tương đối tính từ gốc workspace. Có key mà không đặt `MATE_JEV` thì Jev bật, như `MATE_JEV=on`; `MATE_JEV=off` tắt hẳn. `mate core` đọc `.env` lúc bật, nên sửa xong thì chạy `mate core restart` (CON-214). Nếu `.env` sai cú pháp, thiếu đường dẫn hay file key không đọc được, core vẫn chạy và console báo Jev bị tắt ở status line.

| `MATE_JEV` | Jev |
| --- | --- |
| `on` (`true`, `1`, `yes`) | bật; thiếu key thì báo lỗi và tắt |
| không đặt | bật khi có `MATE_JEV_API_KEY_FILE`; không có thì tắt, im lặng |
| `off` (`false`, `0`, `no`) | tắt, không request nào tới Jev |
| `observer`, `fixture` | như `on`: file `.env` cũ còn ghi hai giá trị này |
| giá trị khác | tắt, báo lỗi |

`MATE_JEV_THRESHOLD` trong `.env` cũ không còn tác dụng. `.mate/jev.log` và `.mate/screens/` cũng là của bản cũ: không gì ghi hay đọc chúng nữa, xoá được.

## Kết quả có ý nghĩa gì?

Jev phân loại một ảnh chụp text thành một trong bảy nhãn:

| Nhãn | Ý nghĩa |
| --- | --- |
| `quota_warning` | Gần giới hạn, chưa có bằng chứng request đang bị chặn |
| `quota_exhausted` | Notice nói request bị chặn do giới hạn hiện tại |
| `auth_required` | Cần đăng nhập hoặc credential |
| `permission_required` | Có yêu cầu xác nhận quyền hoặc trust |
| `update_notice` | Thông báo cập nhật phần mềm |
| `none` | Không nhận ra notice hiện tại |
| `unknown` | Notice lạ, thiếu hoặc mâu thuẫn thông tin |

Sheet ghi thời điểm capture và confidence từ model. Confidence không phải độ chính xác đã đo; mọi nhãn đều là gợi ý. Agent có thể đã làm việc khác khi kết quả tới. `none` không có nghĩa task đã xong hay mọi lỗi đã hết.

## Dữ liệu và giới hạn

- Một action đọc tối đa 40 dòng cuối của log Crew (`agent.jsonl`, đúng phần `mate peek` in ra), hoặc vài lượt cuối trong host của Mate, gửi tối đa 8 KiB UTF-8 text tới TypeSafe. Crew mà bản mate cũ để lại trong pane Herdr thì bị từ chối, không gửi gì. API key được dùng cho header xác thực.
- Loại ANSI/control sequence, che key của chính client và một số mẫu credential phổ biến. Đây là redaction tốt nhất có thể theo pattern, **không bảo đảm loại hết dữ liệu riêng tư**. Phần gửi đi vẫn có thể chứa prompt, đường dẫn, code hoặc output. Chỉ bật cho nội dung bạn đồng ý gửi tới TypeSafe.
- Dùng `jev-1.13.0` cố định, endpoint HTTPS cố định; không theo redirect, không tự retry; deadline chung 8 giây cho đọc log và gọi API. Response lỗi, nhãn ngoài enum hoặc phân phối xác suất sai bị từ chối.
- Không ghi nội dung đã đọc, response hoặc key vào state/log của mate. Result chỉ nằm trong sheet hiện tại. Action không cache, không background polling, không ghi nhãn vào timeline/inbox.
- Action không tham gia việc gửi, receipts, incidents, quota dispatch hoặc task state. Nó không tự gửi gì cho agent và không cấp quyền.

## Hand-back

Project đặt `autoroute: shadow` hoặc `on` trong `project.yaml` thì auto daemon hỏi Jev về phần Deviations và mục còn mở của một hand-back, hoặc findings của một review (CON-273, CON-274, `internal/route`). Jev chỉ được phủ quyết: nhãn khác `routine` (với review là `in_scope_fix`), confidence dưới `0.85`, hoặc không có câu trả lời thì hand-back để cho Mate. Mỗi câu hỏi gửi tối đa 8 KiB. Jev tắt thì mọi hand-back cần hỏi Jev đều để cho Mate.

## Kiểm thử

```sh
make check
make test-race
MATE_LIVE=1 MATE_JEV_API_KEY_FILE="$HOME/.config/mate/jev-trial-api-key" \
  go test ./internal/notice -run TestLiveJevNotices -v -count=1
```

Live test gửi các fixture **giả lập** trong `internal/notice/testdata/notices.json`, không đọc workspace của người dùng. Biến môi trường `MATE_JEV_API_KEY_FILE` ở đây chỉ dành cho live test; console chỉ đọc `.mate/.env`. Kết quả đầu tiên: [evidence 2026-09-27](evidence/jev-notices-2026-09-27.md). Đây không phải live acceptance của toàn bộ luồng host → console → API.

Hợp đồng request/response theo [TypeSafe API reference](https://docs.typesafe.ai/api); hạn chế model theo [Jev jaggedness](https://docs.typesafe.ai/model-jaggedness/jev-1.13).
