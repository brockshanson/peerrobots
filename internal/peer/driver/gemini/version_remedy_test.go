package gemini

import (
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestGeminiVersionMismatchUserRemedy(t *testing.T) {
	for _, ww := range []bool{false, true} {
		matched := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, ww, shippedPlatform)
		normalized := deriveGeminiCeiling("v"+agyVersionMeasured, fenceVerdict{Verified: true}, ww, shippedPlatform)
		if !reflect.DeepEqual(matched, normalized) {
			t.Fatal("normalized matching version changed ceiling")
		}
		for _, version := range []string{"0.0.1", "9.9.9", ""} {
			t.Run(version, func(t *testing.T) {
				ceiling := deriveGeminiCeiling(version, fenceVerdict{Verified: true}, ww, shippedPlatform)
				got := version
				if got == "" {
					got = "unknown"
				}
				expected := "agy " + got + " is not the measured version (" + agyVersionMeasured + ")"
				if len(ceiling) != len(matched) {
					t.Fatalf("lost slats: %+v", ceiling)
				}
				for slat, p := range ceiling {
					if p.Mode != matched[slat].Mode || p.Enforcement != fence.Honor || p.HonorReason != fence.ReasonUnmeasured {
						t.Fatalf("slat %s policy changed: %+v", slat, p)
					}
					if p.Detail == nil || *p.Detail != expected {
						t.Fatalf("slat %s remedy = %v", slat, p.Detail)
					}
					if strings.Contains(*p.Detail, "TestGemini") || strings.Contains(*p.Detail, "bump") {
						t.Fatalf("maintainer instruction leaked: %s", *p.Detail)
					}
				}
			})
		}
	}
}
