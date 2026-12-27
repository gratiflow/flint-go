package adminauth

import (
	"encoding/base64"
	"html/template"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/gratiflow/flint-go/internal/adminauth"
)

func totpSetupQR(email, secret string) template.URL {
	return RenderTOTPQR(adminauth.TOTPURL(email, secret))
}

// RenderTOTPQR encodes an otpauth URI as a base64 PNG data URL suitable for
// document-boundary setup views without emitting inline SVG markup.
func RenderTOTPQR(otpAuthURL string) template.URL {
	const qrSize = 256
	pngData, err := qrcode.Encode(otpAuthURL, qrcode.Medium, qrSize)
	if err != nil {
		return ""
	}
	// #nosec G203 -- The data URL contains only base64-encoded PNG bytes.
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData))
}
