package adminauth

import (
	"encoding/base64"
	"html/template"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/gratiflow/flint-go/internal/adminauth"
)

func totpSetupQR(email, secret string) template.URL {
	const qrSize = 256
	pngData, err := qrcode.Encode(adminauth.TOTPURL(email, secret), qrcode.Medium, qrSize)
	if err != nil {
		return ""
	}
	// #nosec G203 -- The data URL contains only base64-encoded PNG bytes.
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData))
}
