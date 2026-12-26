package service

import (
	"sort"
	"strings"

	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
)

// GlobalAttachment 是全量聊天附件清单项（跨信道群聊 + 单聊）。
type GlobalAttachment struct {
	ID           string          `json:"id"`
	ChannelID    string          `json:"channelId"`
	ChannelName  string          `json:"channelName"`
	Conversation string          `json:"conversation"` // "group" | "direct"
	PeerID       *string         `json:"peerId"`
	PeerName     *string         `json:"peerName"`
	MessageID    string          `json:"messageId"`
	SenderID     string          `json:"senderId"`
	SenderName   string          `json:"senderName"`
	Direction    string          `json:"direction"`
	State        string          `json:"state"`
	File         FileInfo        `json:"file"`
	CreatedAt    int64           `json:"createdAt"`
	PreviewKind  string          `json:"previewKind"`
	Previewable  bool            `json:"previewable"`
	Openable     bool            `json:"openable"`
	Encryption   EncryptionState `json:"encryption"`
}

type attachmentOverviewBackend interface {
	AllAttachmentsOverview() ([]GlobalAttachment, error)
}

// AllAttachments 对应 Transfers.AllAttachments()：本机全部信道群聊与单聊的聊天附件清单。
func (t *Transfers) AllAttachments() ([]GlobalAttachment, error) {
	b, ok := t.core.(attachmentOverviewBackend)
	if !ok {
		return nil, t.wrapErr(errNoManager)
	}
	out, err := b.AllAttachmentsOverview()
	return out, t.wrapErr(err)
}

// AllAttachmentsOverview 实现 attachmentOverviewBackend。
func (c *Core) AllAttachmentsOverview() ([]GlobalAttachment, error) {
	c.Touch()
	st, selfID, blobKey, err := c.attachmentStore()
	if err != nil {
		return nil, err
	}
	crypto.Zero(blobKey)
	channels, err := st.ListChannels()
	if err != nil {
		return nil, NewAppError(CodeInternal, "读取信道失败")
	}
	nameCache := map[string]string{}
	memberName := func(ch *store.Channel, memberID string) string {
		id := strings.ToLower(strings.TrimSpace(memberID))
		if id == "" {
			return ""
		}
		key := ch.ID + ":" + id
		if name, ok := nameCache[key]; ok {
			return name
		}
		name := ""
		if m, gerr := st.GetMember(ch.PK, id); gerr == nil {
			name = strings.TrimSpace(m.Alias)
		}
		if name == "" {
			name = shortID(id)
		}
		nameCache[key] = name
		return name
	}
	out := make([]GlobalAttachment, 0)
	for i := range channels {
		ch := channels[i]
		recs, lerr := st.ListFiles(ch.PK)
		if lerr != nil {
			return nil, NewAppError(CodeInternal, "读取附件失败")
		}
		for _, rec := range recs {
			att := attachmentFromRecord(rec, ch.ID, selfID)
			msgID := ""
			if len(rec.MessageID) == 16 {
				msgID = uuidString(rec.MessageID)
			}
			item := GlobalAttachment{
				ID:           att.ID,
				ChannelID:    ch.ID,
				ChannelName:  ch.Name,
				Conversation: "group",
				MessageID:    msgID,
				SenderID:     att.SenderID,
				Direction:    att.Direction,
				State:        att.State,
				File:         att.File,
				CreatedAt:    att.CreatedAt,
				PreviewKind:  att.PreviewKind,
				Previewable:  att.Previewable,
				Openable:     att.Openable,
				Encryption:   att.Encryption,
			}
			if rec.PeerID != "" {
				pid := strings.ToLower(rec.PeerID)
				item.Conversation = "direct"
				p := pid
				item.PeerID = &p
				pn := memberName(&ch, pid)
				item.PeerName = &pn
			}
			senderID := att.SenderID
			if senderID == selfID {
				if nick := c.effectiveNickname(ch.ID); nick != "" {
					item.SenderName = nick
				} else {
					item.SenderName = "我"
				}
			} else {
				item.SenderName = memberName(&ch, senderID)
			}
			out = append(out, item)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}
