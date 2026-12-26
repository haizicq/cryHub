package service

import (
	"bytes"
	"encoding/json"
	"strings"

	"cryhub/client/internal/store"
	"cryhub/shared/crypto"
)

const (
	metaChannelRSAPrivPrefix = "channel-rsa-priv:"
	metaChannelRSAPubPrefix  = "channel-rsa-pub:"
	channelBundleVersion     = 1
	inviteLinkPrefix         = "cryhub://invite/"
)

func metaChannelRSAPriv(channelID string) string { return metaChannelRSAPrivPrefix + channelID }
func metaChannelRSAPub(channelID string) string  { return metaChannelRSAPubPrefix + channelID }

// channelChatKeys 读取信道独立聊天 RSA 密钥对；旧信道缺失时生成并持久化（加密存于 meta）。
func (c *Core) channelChatKeys(st *store.Store, channelID string) (privPEM, pubPEM string, err error) {
	c.rsaMu.Lock()
	defer c.rsaMu.Unlock()
	if priv, perr := st.GetMeta(metaChannelRSAPriv(channelID)); perr == nil && len(priv) > 0 {
		if pub, uerr := st.GetMeta(metaChannelRSAPub(channelID)); uerr == nil && len(pub) > 0 {
			return string(priv), string(pub), nil
		}
	}
	priv, pub, err := crypto.GenerateChatRSAKeyPair()
	if err != nil {
		return "", "", WrapError(err)
	}
	if err := st.PutMeta(metaChannelRSAPriv(channelID), []byte(priv)); err != nil {
		return "", "", WrapError(err)
	}
	if err := st.PutMeta(metaChannelRSAPub(channelID), []byte(pub)); err != nil {
		return "", "", WrapError(err)
	}
	return priv, pub, nil
}

func (c *Core) storeChannelChatKeys(st *store.Store, channelID, privPEM, pubPEM string) error {
	if _, err := crypto.ParseRSAPrivateKeyPEM(privPEM); err != nil {
		return WrapError(err)
	}
	if _, err := crypto.ParseRSAPublicKeyPEM(pubPEM); err != nil {
		return WrapError(err)
	}
	c.rsaMu.Lock()
	defer c.rsaMu.Unlock()
	if err := st.PutMeta(metaChannelRSAPriv(channelID), []byte(privPEM)); err != nil {
		return WrapError(err)
	}
	if err := st.PutMeta(metaChannelRSAPub(channelID), []byte(pubPEM)); err != nil {
		return WrapError(err)
	}
	return nil
}

// encryptChatBody 用信道 RSA 私钥加密聊天正文（旧数据无信封标记时保持明文兼容读取）。
func (c *Core) encryptChatBody(st *store.Store, channelID string, plaintext []byte) ([]byte, error) {
	priv, _, err := c.channelChatKeys(st, channelID)
	if err != nil {
		return nil, err
	}
	out, err := crypto.EncryptChatText(priv, plaintext)
	if err != nil {
		return nil, WrapError(err)
	}
	return out, nil
}

// decryptChatBody 用信道 RSA 公钥解密聊天正文；兼容升级前的明文正文。
func (c *Core) decryptChatBody(st *store.Store, channelID string, body []byte) ([]byte, error) {
	if !crypto.IsChatEnvelope(body) {
		return body, nil
	}
	_, pub, err := c.channelChatKeys(st, channelID)
	if err != nil {
		return nil, err
	}
	out, err := crypto.DecryptChatText(pub, body)
	if err != nil {
		return nil, WrapError(err)
	}
	return out, nil
}

type channelExportBundle struct {
	Version   int                  `json:"version"`
	ExpiresAt int64                `json:"expiresAt"`
	RelayAddr string               `json:"relayAddr"`
	Network   NetworkProfile       `json:"network"`
	Channel   channelExportChannel `json:"channel"`
	ChatKeys  channelChatKeys      `json:"chatKeys"`
}

type channelExportChannel struct {
	ID               string                   `json:"id"`
	Name             string                   `json:"name"`
	KeyID            string                   `json:"keyId"`
	ChannelKey       []byte                   `json:"channelKey"`
	OwnerFingerprint string                   `json:"ownerFingerprint"`
	Watermark        *channelWatermarkSetting `json:"watermark,omitempty"`
}

// channelWatermarkSetting 是邀请包中的可选水印策略（缺省/ null 视为 true）。
type channelWatermarkSetting struct {
	Enabled *bool `json:"enabled"`
}

func boolPtr(v bool) *bool { return &v }

// validateInviteWatermark 严格校验 channel.watermark：字段缺失或 null 合法（缺省 true）；
// 存在时必须为对象且 enabled 为 bool，否则返回 CHANNEL_INVALID「邀请中的水印设置无效」。
func validateInviteWatermark(raw []byte) *AppError {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil // 其他结构错误由现有流程报通用 CHANNEL_INVALID
	}
	chRaw, ok := top["channel"]
	if !ok {
		return nil
	}
	var ch map[string]json.RawMessage
	if err := json.Unmarshal(chRaw, &ch); err != nil {
		return nil
	}
	wmRaw, ok := ch["watermark"]
	if !ok {
		return nil
	}
	wmRaw = bytes.TrimSpace(wmRaw)
	if len(wmRaw) == 0 || bytes.Equal(wmRaw, []byte("null")) {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(wmRaw, &obj); err != nil || obj == nil {
		return NewAppError(CodeChannelInvalid, "邀请中的水印设置无效")
	}
	enRaw, ok := obj["enabled"]
	if !ok {
		return NewAppError(CodeChannelInvalid, "邀请中的水印设置无效")
	}
	enRaw = bytes.TrimSpace(enRaw)
	if !bytes.Equal(enRaw, []byte("true")) && !bytes.Equal(enRaw, []byte("false")) {
		return NewAppError(CodeChannelInvalid, "邀请中的水印设置无效")
	}
	return nil
}

type channelChatKeys struct {
	PrivateKey string `json:"privateKey"`
	PublicKey  string `json:"publicKey"`
}

// sealChannelBundle 把网络、信道与聊天 RSA 密钥封装为 JSON 并用软件固定 RSA 私钥加密为字符串。
func sealChannelBundle(bundle channelExportBundle) (string, error) {
	raw, err := json.Marshal(bundle)
	if err != nil {
		return "", WrapError(err)
	}
	out, err := crypto.SealChannelExport(raw)
	if err != nil {
		return "", WrapError(err)
	}
	return out, nil
}

// openChannelBundle 用软件固定 RSA 公钥解密导入字符串并校验结构/过期时间。
func (c *Core) openChannelBundle(text string) (*channelExportBundle, error) {
	text = strings.TrimSpace(text)
	text = strings.TrimPrefix(text, inviteLinkPrefix)
	if text == "" {
		return nil, NewAppError(CodeChannelInvalid, "邀请内容为空")
	}
	raw, err := crypto.OpenChannelExport(text)
	if err != nil {
		return nil, NewAppError(CodeChannelInvalid, "邀请无效或已过期")
	}
	if appErr := validateInviteWatermark(raw); appErr != nil {
		return nil, appErr
	}
	var bundle channelExportBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return nil, NewAppError(CodeChannelInvalid, "邀请无效或已过期")
	}
	if bundle.Version != channelBundleVersion {
		return nil, NewAppError(CodeChannelInvalid, "邀请版本不支持")
	}
	if bundle.ExpiresAt > 0 && c.opts.Now().Unix() > bundle.ExpiresAt {
		return nil, NewAppError(CodeChannelInvalid, "邀请无效或已过期")
	}
	if len(bundle.Channel.ChannelKey) != 32 || bundle.Channel.ID == "" {
		return nil, NewAppError(CodeChannelInvalid, "邀请无效或已过期")
	}
	if crypto.ChannelID(bundle.Channel.ChannelKey) != strings.ToUpper(bundle.Channel.ID) {
		return nil, NewAppError(CodeChannelInvalid, "邀请无效或已过期")
	}
	if strings.TrimSpace(bundle.Network.Host) == "" || bundle.Network.Port < 1 || bundle.Network.Port > 65535 {
		return nil, NewAppError(CodeChannelInvalid, "邀请中的网络配置无效")
	}
	if _, err := crypto.ParseRSAPrivateKeyPEM(bundle.ChatKeys.PrivateKey); err != nil {
		return nil, NewAppError(CodeChannelInvalid, "邀请中的聊天密钥无效")
	}
	if _, err := crypto.ParseRSAPublicKeyPEM(bundle.ChatKeys.PublicKey); err != nil {
		return nil, NewAppError(CodeChannelInvalid, "邀请中的聊天密钥无效")
	}
	return &bundle, nil
}
