# SEI Injection trong MediaMTX

Chèn NAL **user_data_unregistered** (SEI payloadType=5) vào luồng H.264/H.265
tại bitstream level — không re-encode — mỗi access unit nhận một SEI ngay
trước VCL slice đầu tiên.

---

## Cấu trúc SEI được chèn

```
[NAL header]          1 byte  (H.264: 0x06 / H.265: 0x4E 0x01)
[payloadType]         1 byte  = 0x05  (user_data_unregistered)
[payloadSize]         1+ byte (variable-length: 0xFF×n + remainder)
[namespace UUID]     16 byte  (cố định, xác định nguồn gốc — cấu hình qua yaml)
[data từ provider]    N byte  (tuỳ dataType: PTS / random UUID / JSON)
[RBSP trailing]       1 byte  = 0x80
```

---

## Cấu hình YAML (per-path)

```yaml
paths:
  mystream:
    seiInject:
      enabled: true
      uuid: "6d656469-616d-7478-8000-000000000001"   # namespace cố định
      dataType: json                                   # pts | randomUUID | json
      jsonData: '{"source":"cam1","location":"lobby"}'
```

### Các tham số

| Tham số | Kiểu | Mặc định | Mô tả |
|---------|------|----------|-------|
| `enabled` | bool | `false` | Bật/tắt SEI injection cho path này |
| `uuid` | string | `6d656469-616d-7478-8000-000000000001` | UUID namespace cố định (RFC 4122), gắn vào mọi SEI để nhận dạng nguồn |
| `dataType` | string | `pts` | Loại dữ liệu sau UUID — xem bảng bên dưới |
| `jsonData` | string | `""` | Bắt buộc khi `dataType: json` |

### Các dataType

| Giá trị | Bytes | Mô tả |
|---------|-------|-------|
| `pts` | 8 | PTS của frame (big-endian int64, clock-rate units). Dùng để đo latency. |
| `randomUUID` | 16 | UUID v4 ngẫu nhiên sinh mỗi frame. Dùng để định danh từng frame. |
| `json` | N | Chuỗi UTF-8 tĩnh từ trường `jsonData`. Dùng để nhúng metadata. |

---

## Build

```bash
cd /home/chumano/repos/mediamtx

# binary mediamtx (đã tích hợp SEI injection)
go build -o mediamtx .

# tool verify (tuỳ chọn)
go build ./tools/sei-verify/
```

---

## Chạy mediamtx

### Config mẫu với SEI injection

```yaml
logLevel: info
rtsp: yes
rtspAddress: :8554
rtmp: no
hls: no
webrtc: no
srt: no
moq: no
paths:
  test:
    seiInject:
      enabled: true
      uuid: "6d656469-616d-7478-8000-000000000001"
      dataType: json
      jsonData: '{"source":"cam1","location":"lobby","version":"1.0"}'
```

### Khởi động

```bash
./mediamtx mediamtx.yml
```

Log bình thường:

```
INF [RTSP] started with listeners on :8554 (TCP/RTSP) ...
```

---

## Publish stream test (ffmpeg)

```bash
# Dùng test source
ffmpeg -re \
  -f lavfi -i testsrc=size=320x240:rate=25 \
  -c:v libx264 -preset ultrafast -tune zerolatency \
  -x264opts keyint=25:min-keyint=25 \
  -f rtsp -rtsp_transport tcp \
  rtsp://127.0.0.1:8554/test

# Dùng file thật
ffmpeg -re -i input.mp4 \
  -c:v copy \
  -f rtsp -rtsp_transport tcp \
  rtsp://127.0.0.1:8554/test
```

---

## Verify SEI với tool `sei-verify`

```bash
go run ./tools/sei-verify/ rtsp://127.0.0.1:8554/test

# hoặc địa chỉ production
go run ./tools/sei-verify/ rtsp://100.64.0.153:8554/test
```

### Kết quả mẫu — dataType: json

```
Connecting to rtsp://127.0.0.1:8557/test ...

Stream: 1 media(s)

[H264] track found — setting up

Reading for 30 s (Ctrl-C to stop early)...

  [frame    1] SEI  UUID=6d656469616d74788000000000000001  data={"source":"cam1","location":"lobby","version":"1.0"}
  [frame    2] SEI  UUID=6d656469616d74788000000000000001  data={"source":"cam1","location":"lobby","version":"1.0"}
  ...
  [frame  750] SEI  UUID=6d656469616d74788000000000000001  data={"source":"cam1","location":"lobby","version":"1.0"}

[H264] frames=750  SEI=750  coverage=100.0%  lastUUID=6d656469616d74788000000000000001
```

### Kết quả mẫu — dataType: randomUUID

```
  [frame    1] SEI  UUID=6d656469616d74788000000000000001  data=uuid=8b07591a913449159678ac0914fefc1a
  [frame    2] SEI  UUID=6d656469616d74788000000000000001  data=uuid=6753c1cf42434beca32ac44fb4004e32
  [frame    3] SEI  UUID=6d656469616d74788000000000000001  data=uuid=e25f47f8c2624ae8adb8f43a2e5cc5d8
  ...
[H264] frames=750  SEI=750  coverage=100.0%
```

### Kết quả mẫu — dataType: pts

```
  [frame    1] SEI  UUID=6d656469616d74788000000000000001  data=pts=601200
  [frame    2] SEI  UUID=6d656469616d74788000000000000001  data=pts=604800
  ...
[H264] frames=750  SEI=750  coverage=100.0%
```

**Coverage 100%** = mọi frame đều được inject SEI.

---

## Interface tùy chỉnh (extend)

Để thêm loại data mới, implement interface `SEIDataProvider`:

```go
// internal/stream/sei_data_provider.go
type SEIDataProvider interface {
    Data(pts int64) []byte
}
```

Ví dụ — embed frame counter:

```go
type FrameCounterProvider struct {
    count int64
}

func (p *FrameCounterProvider) Data(_ int64) []byte {
    p.count++
    var b [8]byte
    binary.BigEndian.PutUint64(b[:], uint64(p.count))
    return b[:]
}
```

Sau đó thêm case vào `NewSEIDataProvider()` trong `sei_data_provider.go` và thêm giá trị mới vào `SEIDataType` trong `conf/sei_inject.go`.

---

## Pipeline xử lý bên trong

```
unit.Unit (PayloadH264 / PayloadH265)
    │
    ├─ formatUpdater   — đọc SPS/PPS/VPS, cập nhật format description
    │
    ├─ unitRemuxer     — sắp xếp NAL (prepend SPS+PPS cho keyframe, xóa AUD)
    │
    ├─ seiInjector     — chèn SEI trước VCL đầu tiên  ← điểm mới
    │       │
    │       ├─ namespace UUID (cố định từ config)
    │       └─ SEIDataProvider.Data(pts) → bytes
    │
    └─ rtpEncoder      — đóng gói thành RTP packets → subscriber
```

---

## Các file liên quan

| File | Vai trò |
|------|---------|
| `internal/conf/sei_inject.go` | `SEIInjectConf`, `SEIDataType` với JSON/env unmarshaling |
| `internal/stream/sei_data_provider.go` | Interface `SEIDataProvider` + 3 implementations |
| `internal/stream/sei_injector.go` | Build SEI NAL (H.264/H.265), chèn trước VCL |
| `internal/stream/stream_format.go` | Khởi tạo injector từ config |
| `internal/stream/sub_stream_format.go` | Gọi injector sau `unitRemuxer`, trước `rtpEncoder` |
| `internal/core/path.go` | Truyền `SEIInjectConf` vào `stream.Stream` |
| `tools/sei-verify/main.go` | Client RTSP đọc stream và parse SEI để verify |
| `tools/sei-inject/main.go` | Demo standalone (không cần mediamtx) |

---

## Lưu ý

- SEI được chèn ở **output side** (sau remux), không ảnh hưởng đến publisher gốc.
- `enabled: false` (mặc định) → không có overhead, injector không được tạo.
- UUID namespace giống nhau cho mọi subscriber của cùng stream.
- Codec khác (AV1, VP9, …) không bị ảnh hưởng.
- `jsonData` không được validate là JSON hợp lệ — bất kỳ chuỗi UTF-8 nào đều được chấp nhận.
