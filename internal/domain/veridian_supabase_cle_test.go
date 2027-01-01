package domain

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// Une signature calculée avec une clé vide est refusée : la clé vide n'est jamais un secret valide.
func TestVeridianSupabaseCleVideRefusee(t *testing.T) {
	payload := []byte(`{"test":"data"}`)
	id := "msg-1"
	ts := strconv.FormatInt(time.Now().Unix(), 10) // horodatage courant : la tolérance de la bibliothèque ne doit pas être la cause du refus
	mac := hmac.New(sha256.New, []byte{})
	mac.Write([]byte(fmt.Sprintf("%s.%s.%s", id, ts, payload)))
	sig := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))

	err := ValidateSupabaseWebhookSignature(payload, sig, ts, id, "")
	assert.Error(t, err, "une signature à clé vide doit être refusée")
}

// L'enregistrement du réglage refuse une clé de signature vide, en clair comme chiffrée.
func TestVeridianSupabaseReglageSansCle(t *testing.T) {
	assert.Error(t, (&SupabaseAuthEmailHookSettings{}).Validate())
	assert.NoError(t, (&SupabaseAuthEmailHookSettings{SignatureKey: "v1,whsec_abc"}).Validate())
	assert.NoError(t, (&SupabaseAuthEmailHookSettings{EncryptedSignatureKey: "x"}).Validate())
}
