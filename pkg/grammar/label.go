package grammar

import (
	"crypto/hmac"
	"crypto/sha256"
	"math/big"
	"strings"
)

const labelLen = 16

// DeriveLabel gives a client that sent no label token an id that stays
// the same as long as the salt does.
func DeriveLabel(salt []byte, identity string) string {
	mac := hmac.New(sha256.New, salt)
	mac.Write([]byte(identity))
	sum := mac.Sum(nil)
	text := new(big.Int).SetBytes(sum).Text(36)
	if len(text) < labelLen {
		text = strings.Repeat("0", labelLen-len(text)) + text
	}
	return text[:labelLen]
}
