package crypto

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
)

// 软件固定 RSA 密钥对：仅用于信道导出（私钥变换）与导入（公钥还原）。
// 该密钥对属于软件内置传递层，与每个信道独立的聊天 RSA 密钥对完全独立。
const softwareRSAPrivatePEM = `-----BEGIN RSA PRIVATE KEY-----
MIIEowIBAAKCAQEAox5hJq2/bQI4wcWyIl1rjSPkFz+FemGGjG9ekBE7iGkbJinD
DukEwUmD6G6IwMWV+fnUmOqTD4AN4UZ7bMUaluZ6kC2xgmyJmEkxelTAnkOsY2jo
BeoS4NVLRQKWxF/UpjEZ5/7VufGnDLtZVZyFf+Hap76M+JrkUc3lcy2ii5ib6SmN
Qv4OhS7U8mHYdYR/rvwMvfKsNS+niR8K289Z0GI6TO5PsZtY61/wn5aEyjqYWxiw
ZB8BybEOppA2OAMsyp0h0tXj+DdgWTInjv798zjBQH0wEcx2DdrnMqs1lzDLNEzl
Wc7OUG8ROLSuOgsgYw40yTwJ95f/OFGXh7/iMQIDAQABAoIBAACZPXEHZTLwtaWc
ZJ10q07eyVj+fi5nSjectwOfVJEZFaTrtVAKMd7Ftsq1ESJn9zduH8YZ4kVFyoc/
m3dYN9NC8EM0L7kTTeP1rM1On1BVXj4VJfjTlZMmpTqRGl2JHn4novkzebRPezX0
QA0s4F6KRSOlct38r4bPUx67laOef71Ia403IM0B9iS+vF1BPQGT1T5NxXWoeEGS
ACZhFhobHbpTPkXxyRDXGL4Ri6JtBHjziR/kQ3hY7OweFNXBpxjVx/xyQy8wqjuC
0mBuWFWzkuR7aYNeKqiV7czuR0a+LRw+GJWDIxNx0Xtix3phfAlNOVrNvtkgeJ82
uzEAnzkCgYEA5j+mqwZjM/20pKswsjdTOZH9ZOQQaVlT8a2t3WM0deDgT36FzO/G
cCw7OXJmdzCiyxSegs0MP152XLKnQ6cNDqs2+CnyzKIJGKrCUp1qq7YFV+pG5Nie
iEAwvikMr6/SiC+KI8J6AS9VVxhHdh9/u6DT0X6mwm4zuFC80OnIXLUCgYEAtVyz
fgjJrBTFEkDvCYNFwLiTVkZxJjGfIMqrfOaGJ1LNI0jZxRXcWXHMRzvIleFIE4/q
ZY0UgNZRSzAMH/pa3TRJFKknm+k8M0T/puc7KCTQ2ZOgNismcx+IwFa1MDFl3oO+
Jpk5kF5rPE3rgFDfCoIVf3g/bf4kJS11ebpfmQ0CgYEAmzSS07xViMlfSJUBGVED
783CIo09ptYJKONrTM2/oio46j0eUlvaxuh576p2+ac2RXCbvQ4dUGYLoUboS0lD
Gv0866HTQi+DtDX/EZN9QUxMY8vPiBmhG7UxZi3jmFYLs7NgCeThOwU+IJyEJ1Lq
Vn796bzXCj8g7AC4lpbQcfUCgYAtXsp8biBdjziZz2q9O3zYsJQTUj3+Kw2++1SZ
Q2YuMjWlbRUli8l7Cs/qxhbw/9GzKx6dVwTZEkR2BcgSu+O9UNYzd/mztE5eGRXH
oDMZYNRqidbblkHhLPNeApMDQmhUmSqZp11SM3yqMmgGyrRxgYd1QxTDJH/QWSX5
VNmThQKBgASGCyDZqj3TlQQJRRzxNq9xlAZnKMJuURzag5CXGl7XJYJT29iTKWt/
grNOwpIQ5YY/4je2QmRvK72CvaQZTzF8sK88I5d0JPGdBhsBM1+BexWR68VpjA6r
Hc918pzx+hfM9trJPogWibdnA1h4eBOBH7msxAOiURU7E6SNS4c4
-----END RSA PRIVATE KEY-----
`

const softwareRSAPublicPEM = `-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAox5hJq2/bQI4wcWyIl1r
jSPkFz+FemGGjG9ekBE7iGkbJinDDukEwUmD6G6IwMWV+fnUmOqTD4AN4UZ7bMUa
luZ6kC2xgmyJmEkxelTAnkOsY2joBeoS4NVLRQKWxF/UpjEZ5/7VufGnDLtZVZyF
f+Hap76M+JrkUc3lcy2ii5ib6SmNQv4OhS7U8mHYdYR/rvwMvfKsNS+niR8K289Z
0GI6TO5PsZtY61/wn5aEyjqYWxiwZB8BybEOppA2OAMsyp0h0tXj+DdgWTInjv79
8zjBQH0wEcx2DdrnMqs1lzDLNEzlWc7OUG8ROLSuOgsgYw40yTwJ95f/OFGXh7/i
MQIDAQAB
-----END PUBLIC KEY-----
`

const (
	rsaTransformBlockBytes = 245
	chatEnvelopeMagic      = "CRYR1"
	chatEnvelopeAAD        = "cryhub/v1/rsa-chat"
)

// GenerateChatRSAKeyPair 生成信道独立的聊天 RSA 密钥对（PKCS1 私钥 / PKIX 公钥 PEM）。
func GenerateChatRSAKeyPair() (privatePEM, publicPEM string, err error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", "", err
	}
	privDER := x509.MarshalPKCS1PrivateKey(key)
	pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return "", "", err
	}
	privatePEM = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: privDER}))
	publicPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	return privatePEM, publicPEM, nil
}

// ParseRSAPrivateKeyPEM 解析 PKCS1 私钥 PEM。
func ParseRSAPrivateKeyPEM(text string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(text)))
	if block == nil {
		return nil, errors.New("crypto: invalid rsa private pem")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("crypto: not an rsa private key")
	}
	return key, nil
}

// ParseRSAPublicKeyPEM 解析 PKIX 公钥 PEM。
func ParseRSAPublicKeyPEM(text string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(strings.TrimSpace(text)))
	if block == nil {
		return nil, errors.New("crypto: invalid rsa public pem")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("crypto: not an rsa public key")
	}
	return key, nil
}

func rsaPrivateBlocks(priv *rsa.PrivateKey, payload []byte) []byte {
	k := priv.Size()
	plain := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(plain[:4], uint32(len(payload)))
	copy(plain[4:], payload)
	if rem := len(plain) % rsaTransformBlockBytes; rem != 0 {
		plain = append(plain, make([]byte, rsaTransformBlockBytes-rem)...)
	}
	blocks := len(plain) / rsaTransformBlockBytes
	out := make([]byte, 0, blocks*k)
	m := new(big.Int)
	c := new(big.Int)
	blockBytes := make([]byte, k)
	for i := 0; i < blocks; i++ {
		m.SetBytes(plain[i*rsaTransformBlockBytes : (i+1)*rsaTransformBlockBytes])
		c.Exp(m, priv.D, priv.N)
		for j := range blockBytes {
			blockBytes[j] = 0
		}
		c.FillBytes(blockBytes)
		out = append(out, blockBytes...)
	}
	return out
}

func rsaPublicBlocks(pub *rsa.PublicKey, ciphertext []byte) ([]byte, error) {
	k := pub.Size()
	if len(ciphertext) == 0 || len(ciphertext)%k != 0 {
		return nil, ErrDecrypt
	}
	blocks := len(ciphertext) / k
	plain := make([]byte, 0, blocks*rsaTransformBlockBytes)
	m := new(big.Int)
	c := new(big.Int)
	blockBytes := make([]byte, rsaTransformBlockBytes)
	e := big.NewInt(int64(pub.E))
	for i := 0; i < blocks; i++ {
		m.SetBytes(ciphertext[i*k : (i+1)*k])
		c.Exp(m, e, pub.N)
		if c.BitLen() > rsaTransformBlockBytes*8 {
			return nil, ErrDecrypt
		}
		for j := range blockBytes {
			blockBytes[j] = 0
		}
		c.FillBytes(blockBytes)
		plain = append(plain, blockBytes...)
	}
	if len(plain) < 4 {
		return nil, ErrDecrypt
	}
	n := int(binary.BigEndian.Uint32(plain[:4]))
	if n < 0 || 4+n > len(plain) {
		return nil, ErrDecrypt
	}
	return append([]byte(nil), plain[4:4+n]...), nil
}

// SealChannelExport 使用软件固定 RSA 私钥加密导出 JSON，返回可读字符串。
func SealChannelExport(plaintext []byte) (string, error) {
	priv, err := ParseRSAPrivateKeyPEM(softwareRSAPrivatePEM)
	if err != nil {
		return "", err
	}
	enc := rsaPrivateBlocks(priv, plaintext)
	return base64.RawURLEncoding.EncodeToString(enc), nil
}

// OpenChannelExport 使用软件固定 RSA 公钥还原导出字符串。
func OpenChannelExport(text string) ([]byte, error) {
	pub, err := ParseRSAPublicKeyPEM(softwareRSAPublicPEM)
	if err != nil {
		return nil, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(text))
	if err != nil {
		return nil, ErrDecrypt
	}
	return rsaPublicBlocks(pub, raw)
}

// IsChatEnvelope 判断消息正文是否已采用信道 RSA 加密包。
func IsChatEnvelope(body []byte) bool {
	return len(body) >= len(chatEnvelopeMagic) && string(body[:len(chatEnvelopeMagic)]) == chatEnvelopeMagic
}

func rsaWrap32WithPrivate(priv *rsa.PrivateKey, key []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, ErrInvalidKey
	}
	m := new(big.Int).SetBytes(key)
	c := new(big.Int).Exp(m, priv.D, priv.N)
	out := make([]byte, priv.Size())
	c.FillBytes(out)
	return out, nil
}

func rsaUnwrap32WithPublic(pub *rsa.PublicKey, wrapped []byte) ([]byte, error) {
	if len(wrapped) != pub.Size() {
		return nil, ErrDecrypt
	}
	c := new(big.Int).SetBytes(wrapped)
	m := new(big.Int).Exp(c, big.NewInt(int64(pub.E)), pub.N)
	if m.BitLen() > 256 {
		return nil, ErrDecrypt
	}
	out := make([]byte, 32)
	m.FillBytes(out)
	return out, nil
}

// EncryptChatText 用信道 RSA 私钥加密聊天正文（混合包：私钥保护随机内容密钥，AEAD 加密正文）。
func EncryptChatText(privatePEM string, plaintext []byte) ([]byte, error) {
	priv, err := ParseRSAPrivateKeyPEM(privatePEM)
	if err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	wrapped, err := rsaWrap32WithPrivate(priv, key)
	if err != nil {
		return nil, err
	}
	sealed, err := Seal(key, plaintext, []byte(chatEnvelopeAAD))
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(chatEnvelopeMagic)+2+len(wrapped)+len(sealed))
	out = append(out, []byte(chatEnvelopeMagic)...)
	var l [2]byte
	binary.BigEndian.PutUint16(l[:], uint16(len(wrapped)))
	out = append(out, l[:]...)
	out = append(out, wrapped...)
	out = append(out, sealed...)
	return out, nil
}

// DecryptChatText 用信道 RSA 公钥解密聊天正文。
func DecryptChatText(publicPEM string, envelope []byte) ([]byte, error) {
	if !IsChatEnvelope(envelope) {
		return nil, ErrDecrypt
	}
	rest := envelope[len(chatEnvelopeMagic):]
	if len(rest) < 2 {
		return nil, ErrDecrypt
	}
	wrappedLen := int(binary.BigEndian.Uint16(rest[:2]))
	rest = rest[2:]
	if wrappedLen <= 0 || wrappedLen > len(rest) {
		return nil, ErrDecrypt
	}
	pub, err := ParseRSAPublicKeyPEM(publicPEM)
	if err != nil {
		return nil, err
	}
	key, err := rsaUnwrap32WithPublic(pub, rest[:wrappedLen])
	if err != nil {
		return nil, err
	}
	return Open(key, rest[wrappedLen:], []byte(chatEnvelopeAAD))
}

// WrapDEKWithPrivateKey 用信道 RSA 私钥加密文件 DEK（32 字节）。
func WrapDEKWithPrivateKey(privatePEM string, dek []byte) ([]byte, error) {
	priv, err := ParseRSAPrivateKeyPEM(privatePEM)
	if err != nil {
		return nil, err
	}
	return rsaWrap32WithPrivate(priv, dek)
}

// UnwrapDEKWithPublicKey 用信道 RSA 公钥解密文件 DEK。
func UnwrapDEKWithPublicKey(publicPEM string, wrapped []byte) ([]byte, error) {
	pub, err := ParseRSAPublicKeyPEM(publicPEM)
	if err != nil {
		return nil, err
	}
	return rsaUnwrap32WithPublic(pub, wrapped)
}
