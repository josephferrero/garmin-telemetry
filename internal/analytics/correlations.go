package analytics

import (
	"math"
	"sort"
	"time"

	"github.com/josephferrero/garmin-telemetry/internal/db"
)

// MetricDef describes a selectable correlation driver or outcome variable.
type MetricDef struct {
	Key   string
	Label string
	Unit  string
}

var Drivers = []MetricDef{
	{Key: "trimp", Label: "Daily TRIMP Load", Unit: "TRIMP"},
	{Key: "strength_trimp", Label: "Strength Load", Unit: "TRIMP"},
	{Key: "hike_elev", Label: "Hike Elevation Gain", Unit: "m"},
	{Key: "stress", Label: "Daytime Avg Stress", Unit: "lvl"},
	{Key: "vigorous", Label: "Vigorous Minutes", Unit: "min"},
	{Key: "bedtime_delay", Label: "Bedtime Delay", Unit: "min"},
	{Key: "sleep_hours", Label: "Sleep Duration", Unit: "h"},
}

var Outcomes = []MetricDef{
	{Key: "hrv_z", Label: "HRV Z-Score", Unit: "SD"},
	{Key: "rhr_delta", Label: "Resting HR Delta", Unit: "bpm"},
	{Key: "sleep_eff", Label: "Sleep Efficiency", Unit: "%"},
	{Key: "bb_charged", Label: "Body Battery Charged", Unit: "pts"},
}

// ScatterPoint is one paired observation for driver[d] -> outcome[d+lag].
type ScatterPoint struct {
	DriverDate  string  `json:"driverDate"`
	OutcomeDate string  `json:"outcomeDate"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
}

// CorrelationCell summarizes the statistical relationship for a (driver, outcome, lag) pair.
type CorrelationCell struct {
	Driver    MetricDef
	Outcome   MetricDef
	LagDays   int
	N         int
	PearsonR  float64
	SpearmanR float64
	PValue    float64
	Slope     float64
	Intercept float64
	Strong    bool // n >= 14 && |SpearmanR| >= 0.15 && PValue < 0.05
	Points    []ScatterPoint
}

// CorrelationMatrix holds the lag matrix for a single chosen outcome across all drivers and lags 0..2.
type CorrelationMatrix struct {
	Outcome MetricDef
	Rows    []CorrelationRow
}

// CorrelationRow holds lags T+0, T+1, T+2 for one driver.
type CorrelationRow struct {
	Driver MetricDef
	Cells  [3]CorrelationCell
}

// FindMetric looks up a MetricDef by key in Drivers or Outcomes.
func FindMetric(list []MetricDef, key string) (MetricDef, bool) {
	for _, m := range list {
		if m.Key == key {
			return m, true
		}
	}
	return MetricDef{}, false
}

// BuildCorrelationMatrix computes T+0, T+1, T+2 correlations for all drivers against outcomeKey.
func BuildCorrelationMatrix(
	outcomeKey string,
	auto AutonomicSummary,
	sleep SleepSummary,
	load LoadSummary,
	activities []db.Activity,
) CorrelationMatrix {
	outcome, ok := FindMetric(Outcomes, outcomeKey)
	if !ok {
		outcome = Outcomes[0]
	}

	// Pre-aggregate sport-specific daily drivers.
	strengthTRIMP := make(map[string]float64)
	hikeElev := make(map[string]float64)
	for _, a := range activities {
		if MatchesSportFilter(a.ActivityType, "strength") {
			strengthTRIMP[a.CalendarDate] += a.TRIMPLoad
		}
		if MatchesSportFilter(a.ActivityType, "hiking") {
			hikeElev[a.CalendarDate] += a.ElevationGainM
		}
	}

	rows := make([]CorrelationRow, len(Drivers))
	for i, drv := range Drivers {
		rows[i].Driver = drv
		for lag := 0; lag <= 2; lag++ {
			rows[i].Cells[lag] = ComputeCorrelation(drv, outcome, lag, auto, sleep, load, strengthTRIMP, hikeElev)
		}
	}
	return CorrelationMatrix{Outcome: outcome, Rows: rows}
}

// ComputeCorrelation builds paired samples driver[d] -> outcome[d+lag] and computes stats.
func ComputeCorrelation(
	drv, out MetricDef,
	lagDays int,
	auto AutonomicSummary,
	sleep SleepSummary,
	load LoadSummary,
	strengthTRIMP map[string]float64,
	hikeElev map[string]float64,
) CorrelationCell {
	cell := CorrelationCell{Driver: drv, Outcome: out, LagDays: lagDays}

	// Sort dates deterministically from autonomic + load timeline.
	dateSet := make(map[string]struct{}, len(auto.Days))
	for _, d := range auto.Days {
		dateSet[d.Date] = struct{}{}
	}
	dates := make([]string, 0, len(dateSet))
	for d := range dateSet {
		dates = append(dates, d)
	}
	sort.Strings(dates)

	var xs, ys []float64
	for _, d := range dates {
		x, okX := driverValue(drv.Key, d, auto, sleep, load, strengthTRIMP, hikeElev)
		if !okX {
			continue
		}
		targetDate := d
		if lagDays > 0 {
			t, err := time.Parse("2006-01-02", d)
			if err != nil {
				continue
			}
			targetDate = t.AddDate(0, 0, lagDays).Format("2006-01-02")
		}
		y, okY := outcomeValue(out.Key, targetDate, auto, sleep)
		if !okY {
			continue
		}
		xs = append(xs, x)
		ys = append(ys, y)
		cell.Points = append(cell.Points, ScatterPoint{
			DriverDate:  d,
			OutcomeDate: targetDate,
			X:           x,
			Y:           y,
		})
	}

	cell.N = len(xs)
	if cell.N < 3 {
		cell.PValue = 1
		return cell
	}

	cell.PearsonR, cell.Slope, cell.Intercept = pearsonAndOLS(xs, ys)
	cell.SpearmanR = spearmanRank(xs, ys)
	cell.PValue = pearsonPValue(cell.SpearmanR, cell.N)
	cell.Strong = cell.N >= 14 && math.Abs(cell.SpearmanR) >= 0.15 && cell.PValue < 0.05
	return cell
}

func driverValue(
	key, date string,
	auto AutonomicSummary,
	sleep SleepSummary,
	load LoadSummary,
	strengthTRIMP, hikeElev map[string]float64,
) (float64, bool) {
	switch key {
	case "trimp":
		dl, ok := load.ByDate[date]
		return dl.TRIMP, ok
	case "strength_trimp":
		// Only include days where any activity or summary exists.
		_, ok := auto.ByDate[date]
		return strengthTRIMP[date], ok
	case "hike_elev":
		_, ok := auto.ByDate[date]
		return hikeElev[date], ok
	case "stress":
		ad, ok := auto.ByDate[date]
		return float64(ad.AvgStress), ok && ad.AvgStress > 0
	case "vigorous":
		dl, ok := load.ByDate[date]
		return dl.ActiveMinutes, ok
	case "bedtime_delay":
		sn, ok := sleep.ByDate[date]
		return sn.BedtimeDelay, ok && sn.HasTiming
	case "sleep_hours":
		sn, ok := sleep.ByDate[date]
		return sn.TotalHours, ok && sn.TotalHours > 0
	default:
		return 0, false
	}
}

func outcomeValue(key, date string, auto AutonomicSummary, sleep SleepSummary) (float64, bool) {
	switch key {
	case "hrv_z":
		ad, ok := auto.ByDate[date]
		return ad.HRVZ, ok && ad.HasHRV && ad.HasHRVBase
	case "rhr_delta":
		ad, ok := auto.ByDate[date]
		return ad.RHRDelta, ok && ad.HasRHR && ad.HasRHRBase
	case "sleep_eff":
		sn, ok := sleep.ByDate[date]
		return sn.EfficiencyPct, ok && sn.EfficiencyPct > 0
	case "bb_charged":
		ad, ok := auto.ByDate[date]
		return float64(ad.BBCharged), ok && ad.BBCharged > 0
	default:
		return 0, false
	}
}

func pearsonAndOLS(xs, ys []float64) (r, slope, intercept float64) {
	n := float64(len(xs))
	var sx, sy float64
	for i := range xs {
		sx += xs[i]
		sy += ys[i]
	}
	mx := sx / n
	my := sy / n

	var num, dx2, dy2 float64
	for i := range xs {
		dx := xs[i] - mx
		dy := ys[i] - my
		num += dx * dy
		dx2 += dx * dx
		dy2 += dy * dy
	}
	if dx2 == 0 || dy2 == 0 {
		return 0, 0, my
	}
	r = num / math.Sqrt(dx2*dy2)
	slope = num / dx2
	intercept = my - slope*mx
	return r, slope, intercept
}

func spearmanRank(xs, ys []float64) float64 {
	rx := rankSlice(xs)
	ry := rankSlice(ys)
	r, _, _ := pearsonAndOLS(rx, ry)
	return r
}

func rankSlice(vals []float64) []float64 {
	type idxVal struct {
		idx int
		val float64
	}
	items := make([]idxVal, len(vals))
	for i, v := range vals {
		items[i] = idxVal{idx: i, val: v}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].val < items[j].val })

	ranks := make([]float64, len(vals))
	for i := 0; i < len(items); {
		j := i + 1
		for j < len(items) && items[j].val == items[i].val {
			j++
		}
		avgRank := float64(i+j-1)/2.0 + 1.0
		for k := i; k < j; k++ {
			ranks[items[k].idx] = avgRank
		}
		i = j
	}
	return ranks
}

// pearsonPValue computes the two-tailed p-value for correlation r with n samples
// via Student's t-distribution: p = I_{df / (df + t^2)}(df/2, 1/2).
func pearsonPValue(r float64, n int) float64 {
	if n <= 2 {
		return 1
	}
	if math.Abs(r) >= 1.0 {
		return 0
	}
	df := float64(n - 2)
	t2 := (r * r * df) / (1.0 - r*r)
	x := df / (df + t2)
	p := regIncBeta(df/2.0, 0.5, x)
	if p < 0 {
		return 0
	}
	if p > 1 {
		return 1
	}
	return p
}

// regIncBeta computes the regularized incomplete beta function I_x(a, b)
// using Lentz's continued fraction (Numerical Recipes).
func regIncBeta(a, b, x float64) float64 {
	if x <= 0 {
		return 0
	}
	if x >= 1 {
		return 1
	}
	lgA, _ := math.Lgamma(a)
	lgB, _ := math.Lgamma(b)
	lgAB, _ := math.Lgamma(a + b)
	bt := math.Exp(lgAB - lgA - lgB + a*math.Log(x) + b*math.Log(1.0-x))
	if x < (a+1.0)/(a+b+2.0) {
		return bt * betacf(a, b, x) / a
	}
	return 1.0 - bt*betacf(b, a, 1.0-x)/b
}

func betacf(a, b, x float64) float64 {
	const maxIter = 200
	const eps = 3e-14
	const fpMin = 1e-30

	qab := a + b
	qap := a + 1.0
	qam := a - 1.0
	c := 1.0
	d := 1.0 - qab*x/qap
	if math.Abs(d) < fpMin {
		d = fpMin
	}
	d = 1.0 / d
	h := d

	for m := 1; m <= maxIter; m++ {
		mf := float64(m)
		m2 := 2.0 * mf

		aa := mf * (b - mf) * x / ((qam + m2) * (a + m2))
		d = 1.0 + aa*d
		if math.Abs(d) < fpMin {
			d = fpMin
		}
		c = 1.0 + aa/c
		if math.Abs(c) < fpMin {
			c = fpMin
		}
		d = 1.0 / d
		h *= d * c

		aa = -(a + mf) * (qab + mf) * x / ((a + m2) * (qap + m2))
		d = 1.0 + aa*d
		if math.Abs(d) < fpMin {
			d = fpMin
		}
		c = 1.0 + aa/c
		if math.Abs(c) < fpMin {
			c = fpMin
		}
		d = 1.0 / d
		del := d * c
		h *= del
		if math.Abs(del-1.0) < eps {
			break
		}
	}
	return h
}
