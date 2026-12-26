package transfer

import "encoding/json"

// MarshalJSON 保证 FileInfo.mime 在为空时输出 null（docs/09 §3：可空字段用 null，不用空串）。
// transfer 层默认 MIME 用空字符串表示“未知”，过桥前统一归一化。
func (f FileInfo) MarshalJSON() ([]byte, error) {
	type fileInfoJSON struct {
		ID          string  `json:"id"`
		Name        string  `json:"name"`
		Size        int64   `json:"size"`
		MIME        *string `json:"mime"`
		BLAKE3      string  `json:"blake3"`
		TotalChunks uint32  `json:"totalChunks"`
	}
	var mime *string
	if f.MIME != "" {
		value := f.MIME
		mime = &value
	}
	return json.Marshal(fileInfoJSON{
		ID:          f.ID,
		Name:        f.Name,
		Size:        f.Size,
		MIME:        mime,
		BLAKE3:      f.BLAKE3,
		TotalChunks: f.TotalChunks,
	})
}
