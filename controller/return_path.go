package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/setting/system_setting"
)

// epayResultPath is the page the Epay gateway sends the payer's phone back to
// after the payment. It has to stay anonymous: the phone that scanned the QR
// code is normally the payer's, and it may not hold a session of its own.
const epayResultPath = "/pay/result"

func paymentReturnPath(suffix string) string {
	base := strings.TrimRight(system_setting.ServerAddress, "/")
	return base + suffix
}
