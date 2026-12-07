package sync

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/analytics"
	"github.com/josephferrero/garmin-telemetry/internal/db"
	"github.com/muktihari/fit/decoder"
	"github.com/muktihari/fit/profile/basetype"
	"github.com/muktihari/fit/profile/filedef"
	"github.com/muktihari/fit/profile/mesgdef"
)

const maxStreamPoints = 1500

// StreamPoint is a single telemetry sample stored in activity_streams.points_json.
type StreamPoint struct {
	T   int     `json:"t"`             // elapsed seconds
	HR  int     `json:"hr,omitempty"`  // bpm
	Alt float64 `json:"alt,omitempty"` // meters
	Spd float64 `json:"spd,omitempty"` // m/s
	Cad int     `json:"cad,omitempty"` // rpm / spm
	Lat float64 `json:"lat,omitempty"` // degrees
	Lon float64 `json:"lon,omitempty"` // degrees
}

// LapSummary holds simplified lap metrics extracted from FIT.
type LapSummary struct {
	LapIndex    int     `json:"lap"`
	DurationSec float64 `json:"durationSec"`
	DistanceM   float64 `json:"distanceM"`
	AvgHR       int     `json:"avgHr"`
	MaxHR       int     `json:"maxHr"`
	ElevGainM   float64 `json:"elevGainM"`
}

// ParsedFIT contains decoded stream points, laps, zone seconds, TRIMP, and recovery metrics.
type ParsedFIT struct {
	Points       []StreamPoint
	Laps         []LapSummary
	Z1, Z2, Z3   float64
	Z4, Z5       float64
	TRIMP        float64
	HRRecovery1m float64
	HasGPS       bool
}

// ZoneBounds holds HR zone lower bounds (Z1..Z5 floors) and resting/max HR.
type ZoneBounds struct {
	RestingHR int
	MaxHR     int
	Z2Floor   int
	Z3Floor   int
	Z4Floor   int
	Z5Floor   int
}

// DefaultZoneBounds returns standard percentage-of-max-HR zone floors.
func DefaultZoneBounds(restingHR, maxHR int) ZoneBounds {
	if restingHR <= 0 {
		restingHR = 55
	}
	if maxHR <= restingHR {
		maxHR = 185
	}
	return ZoneBounds{
		RestingHR: restingHR,
		MaxHR:     maxHR,
		Z2Floor:   int(math.Round(float64(maxHR) * 0.60)),
		Z3Floor:   int(math.Round(float64(maxHR) * 0.70)),
		Z4Floor:   int(math.Round(float64(maxHR) * 0.80)),
		Z5Floor:   int(math.Round(float64(maxHR) * 0.90)),
	}
}

// ParseActivityArchive extracts a .fit file from a ZIP (or raw .fit bytes) and decodes telemetry.
func ParseActivityArchive(raw []byte, zb ZoneBounds) (ParsedFIT, error) {
	fitBytes, err := unwrapFITBytes(raw)
	if err != nil {
		return ParsedFIT{}, err
	}

	dec := decoder.New(bytes.NewReader(fitBytes))
	fitData, err := dec.Decode()
	if err != nil {
		return ParsedFIT{}, fmt.Errorf("decode fit: %w", err)
	}
	act := filedef.NewActivity(fitData.Messages...)

	var parsed ParsedFIT
	if len(act.Records) == 0 {
		return parsed, nil
	}

	var startTime time.Time
	for _, rec := range act.Records {
		if !rec.Timestamp.IsZero() {
			startTime = rec.Timestamp
			break
		}
	}

	allPoints := make([]StreamPoint, 0, len(act.Records))
	var prevTS time.Time
	for _, rec := range act.Records {
		var pt StreamPoint
		if !rec.Timestamp.IsZero() && !startTime.IsZero() {
			pt.T = max(0, int(rec.Timestamp.Sub(startTime).Seconds()))
		}
		if rec.HeartRate != basetype.Uint8Invalid && rec.HeartRate > 0 {
			pt.HR = int(rec.HeartRate)
		}
		if alt := rec.EnhancedAltitudeScaled(); !math.IsNaN(alt) {
			pt.Alt = math.Round(alt*10) / 10
		} else if alt := rec.AltitudeScaled(); !math.IsNaN(alt) {
			pt.Alt = math.Round(alt*10) / 10
		}
		if spd := rec.EnhancedSpeedScaled(); !math.IsNaN(spd) {
			pt.Spd = math.Round(spd*100) / 100
		} else if spd := rec.SpeedScaled(); !math.IsNaN(spd) {
			pt.Spd = math.Round(spd*100) / 100
		}
		if rec.Cadence != basetype.Uint8Invalid && rec.Cadence > 0 {
			pt.Cad = int(rec.Cadence)
		}
		if rec.PositionLat != basetype.Sint32Invalid && rec.PositionLong != basetype.Sint32Invalid {
			lat := rec.PositionLatDegrees()
			lon := rec.PositionLongDegrees()
			if !math.IsNaN(lat) && !math.IsNaN(lon) && (lat != 0 || lon != 0) {
				pt.Lat = lat
				pt.Lon = lon
				parsed.HasGPS = true
			}
		}

		// Accumulate per-sample zone time & TRIMP using delta seconds.
		dt := 1.0
		if !prevTS.IsZero() && !rec.Timestamp.IsZero() {
			diff := rec.Timestamp.Sub(prevTS).Seconds()
			if diff > 0 && diff <= 15 {
				dt = diff
			}
		}
		if !rec.Timestamp.IsZero() {
			prevTS = rec.Timestamp
		}
		if pt.HR > 0 {
			switch {
			case pt.HR >= zb.Z5Floor:
				parsed.Z5 += dt
			case pt.HR >= zb.Z4Floor:
				parsed.Z4 += dt
			case pt.HR >= zb.Z3Floor:
				parsed.Z3 += dt
			case pt.HR >= zb.Z2Floor:
				parsed.Z2 += dt
			default:
				parsed.Z1 += dt
			}
			parsed.TRIMP += analytics.ComputeTRIMP(dt, float64(pt.HR), float64(zb.RestingHR), float64(zb.MaxHR))
		}
		allPoints = append(allPoints, pt)
	}

	parsed.HRRecovery1m = computeHRRecovery1Min(allPoints)
	parsed.Points = downsamplePoints(allPoints, maxStreamPoints)
	parsed.Laps = extractLaps(act.Laps)
	return parsed, nil
}

// ToDBStream serializes ParsedFIT into a db.ActivityStream.
func (p ParsedFIT) ToDBStream(activityID int64) (db.ActivityStream, error) {
	pts, err := json.Marshal(p.Points)
	if err != nil {
		return db.ActivityStream{}, err
	}
	laps, err := json.Marshal(p.Laps)
	if err != nil {
		return db.ActivityStream{}, err
	}
	return db.ActivityStream{
		ActivityID:   activityID,
		PointsJSON:   string(pts),
		LapsJSON:     string(laps),
		HRRecovery1m: p.HRRecovery1m,
		FetchedAt:    time.Now().Unix(),
	}, nil
}

func unwrapFITBytes(raw []byte) ([]byte, error) {
	if len(raw) < 4 {
		return nil, errors.New("empty activity archive")
	}
	if raw[0] == 'P' && raw[1] == 'K' {
		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return nil, fmt.Errorf("open activity zip: %w", err)
		}
		var target *zip.File
		for _, f := range zr.File {
			if bytes.HasSuffix(bytes.ToLower([]byte(f.Name)), []byte(".fit")) {
				target = f
				break
			}
		}
		if target == nil && len(zr.File) == 1 {
			target = zr.File[0]
		}
		if target != nil {
			rc, err := target.Open()
			if err != nil {
				return nil, err
			}
			b, readErr := io.ReadAll(io.LimitReader(rc, 32<<20))
			_ = rc.Close()
			return b, readErr
		}
		return nil, errors.New("zip archive contains no .fit file")
	}
	return raw, nil
}

func extractLaps(laps []*mesgdef.Lap) []LapSummary {
	out := make([]LapSummary, 0, len(laps))
	for i, l := range laps {
		ls := LapSummary{LapIndex: i + 1}
		if d := l.TotalTimerTimeScaled(); !math.IsNaN(d) {
			ls.DurationSec = d
		}
		if dist := l.TotalDistanceScaled(); !math.IsNaN(dist) {
			ls.DistanceM = dist
		}
		if l.AvgHeartRate != basetype.Uint8Invalid {
			ls.AvgHR = int(l.AvgHeartRate)
		}
		if l.MaxHeartRate != basetype.Uint8Invalid {
			ls.MaxHR = int(l.MaxHeartRate)
		}
		if l.TotalAscent != basetype.Uint16Invalid {
			ls.ElevGainM = float64(l.TotalAscent)
		}
		out = append(out, ls)
	}
	return out
}

func computeHRRecovery1Min(pts []StreamPoint) float64 {
	if len(pts) < 10 {
		return 0
	}
	totalT := pts[len(pts)-1].T
	if totalT < 90 {
		return 0
	}
	// Check HR drop across the final 60s of the activity if HR is trending down.
	targetStart := totalT - 60
	var startHR, endHR int
	for _, p := range pts {
		if p.HR <= 0 {
			continue
		}
		if startHR == 0 && p.T >= targetStart {
			startHR = p.HR
		}
		endHR = p.HR
	}
	if startHR > endHR && startHR > 0 {
		return float64(startHR - endHR)
	}
	return 0
}

func downsamplePoints(pts []StreamPoint, limit int) []StreamPoint {
	if len(pts) <= limit || limit <= 2 {
		return pts
	}
	out := make([]StreamPoint, 0, limit)
	step := float64(len(pts)-1) / float64(limit-1)
	for i := range limit {
		idx := int(math.Round(float64(i) * step))
		if idx >= len(pts) {
			idx = len(pts) - 1
		}
		out = append(out, pts[idx])
	}
	return out
}
