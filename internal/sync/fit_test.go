package sync_test

import (
	"archive/zip"
	"bytes"
	"math"
	"testing"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/sync"
	"github.com/muktihari/fit/encoder"
	"github.com/muktihari/fit/profile/filedef"
	"github.com/muktihari/fit/profile/mesgdef"
	"github.com/muktihari/fit/profile/typedef"
)

func TestParseActivityArchiveZIP(t *testing.T) {
	act := filedef.NewActivity()
	t0 := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	act.FileId = *mesgdef.NewFileId(nil).SetType(typedef.FileActivity).SetTimeCreated(t0)

	// 120 seconds: 60s steady Z3 climb (HR=140), 60s cooldown dropping 140 -> 115.
	for i := range 120 {
		hr := uint8(140)
		if i >= 60 {
			hr = uint8(140 - (i-60)*25/60)
		}
		rec := mesgdef.NewRecord(nil).
			SetTimestamp(t0.Add(time.Duration(i) * time.Second)).
			SetHeartRate(hr).
			SetEnhancedAltitudeScaled(100 + float64(i)*0.5).
			SetEnhancedSpeedScaled(1.4).
			SetCadence(55).
			SetPositionLatDegrees(37.90 + float64(i)*0.0001).
			SetPositionLongDegrees(-122.58 - float64(i)*0.0001)
		act.Records = append(act.Records, rec)
	}

	var fitBuf bytes.Buffer
	fitData := act.ToFIT(nil)
	if err := encoder.New(&fitBuf).Encode(&fitData); err != nil {
		t.Fatalf("encode FIT: %v", err)
	}

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	fw, err := zw.Create("12345.fit")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(fitBuf.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	zb := sync.DefaultZoneBounds(55, 185)
	parsed, err := sync.ParseActivityArchive(zipBuf.Bytes(), zb)
	if err != nil {
		t.Fatalf("ParseActivityArchive: %v", err)
	}
	if !parsed.HasGPS {
		t.Fatal("expected HasGPS=true")
	}
	if len(parsed.Points) != 120 {
		t.Fatalf("points = %d, want 120", len(parsed.Points))
	}
	if parsed.Z3 <= 0 || parsed.TRIMP <= 0 {
		t.Fatalf("expected positive Z3 and TRIMP, got Z3=%f TRIMP=%f", parsed.Z3, parsed.TRIMP)
	}
	if parsed.HRRecovery1m < 20 {
		t.Fatalf("expected ~25 bpm 1m recovery, got %f", parsed.HRRecovery1m)
	}
	if math.Abs(parsed.Points[0].Lat-37.90) > 0.001 {
		t.Fatalf("unexpected decoded lat: %f", parsed.Points[0].Lat)
	}
}
