package assets

import (
	"math"
	"time"

	"yukideck/internal/modules/assets/sqlcgen"
)

const maxRecurringCycles = 10000

// recurringCharge represents a single scheduled charge occurrence (prorated or full)
// prior to FX conversion.
type recurringCharge struct {
	Date           time.Time // charge/billing date (used for historical FX lookup)
	PeriodStart    time.Time
	PeriodEnd      time.Time
	Prorated       bool
	Ratio          float64
	OriginalAmount float64
}

type recurringSchedule struct {
	Charges         []recurringCharge
	NextBillingDate *time.Time
	BillingDaysLeft *int
	BillingStatus   string // none | active | renewing_soon | expiring_soon | expired
	EffectivePaidTo *time.Time
	IsOngoing       bool // true if actively accruing ongoing cost today
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func daysBetween(a, b time.Time) int {
	a = truncateDate(a)
	b = truncateDate(b)
	// Use Unix seconds (int64) rather than time.Duration (which clamps at ±292 years).
	return int((b.Unix() - a.Unix()) / 86400)
}

// addBillingCycles advances (or rewinds when k < 0) anchor by k * interval units,
// clamping month-end / leap-day dates cleanly without drifting anchor.Day().
func addBillingCycles(anchor time.Time, interval int32, unit string, k int) time.Time {
	anchor = truncateDate(anchor)
	if interval < 1 {
		interval = 1
	}
	if k == 0 {
		return anchor
	}
	switch unit {
	case "day":
		return anchor.AddDate(0, 0, int(interval)*k)
	case "year":
		return addMonthsAnchored(anchor, int(interval)*12*k)
	default: // "month"
		return addMonthsAnchored(anchor, int(interval)*k)
	}
}

func addMonthsAnchored(anchor time.Time, deltaMonths int) time.Time {
	totalMonths := anchor.Year()*12 + int(anchor.Month()-1) + deltaMonths
	year := totalMonths / 12
	rem := totalMonths % 12
	if rem < 0 {
		rem += 12
		year--
	}
	month := time.Month(rem + 1)
	day := anchor.Day()
	maxDay := daysInMonth(year, month)
	if day > maxDay {
		day = maxDay
	}
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func avgCycleDays(interval int32, unit string) float64 {
	if interval < 1 {
		interval = 1
	}
	switch unit {
	case "day":
		return float64(interval)
	case "year":
		return float64(interval) * 365.2425
	default: // "month"
		return float64(interval) * 30.436875
	}
}

// alignAnchorForStart finds cycle index k0 such that:
//   B0 = addBillingCycles(anchor, interval, unit, k0) <= start < B1 = addBillingCycles(anchor, interval, unit, k0+1)
func alignAnchorForStart(anchor, start time.Time, interval int32, unit string) (k0 int, b0, b1 time.Time) {
	anchor = truncateDate(anchor)
	start = truncateDate(start)
	diffDays := float64(daysBetween(anchor, start))
	k := int(math.Floor(diffDays / avgCycleDays(interval, unit)))

	b0 = addBillingCycles(anchor, interval, unit, k)
	b1 = addBillingCycles(anchor, interval, unit, k+1)

	const maxAlignSteps = 128
	for steps := 0; !b1.After(start) && steps < maxAlignSteps; steps++ {
		k++
		b0 = b1
		b1 = addBillingCycles(anchor, interval, unit, k+1)
	}
	for steps := 0; b0.After(start) && steps < maxAlignSteps; steps++ {
		k--
		b1 = b0
		b0 = addBillingCycles(anchor, interval, unit, k)
	}
	return k, b0, b1
}

// defaultPaidUntil computes the initial period end date when auto_renew is false
// and the user has not specified a custom paid_until date.
func defaultPaidUntil(purchasedAt time.Time, anchorDate *time.Time, interval int32, unit string) time.Time {
	start := truncateDate(purchasedAt)
	anchor := start
	if anchorDate != nil {
		anchor = truncateDate(*anchorDate)
	}
	_, _, b1 := alignAnchorForStart(anchor, start, interval, unit)
	return b1
}

// buildRecurringSchedule builds all billed occurrences up to cutoff (today or retired_at),
// plus next renewal/expiration status for a recurring item.
func buildRecurringSchedule(it sqlcgen.AssetsItem, today time.Time) recurringSchedule {
	today = truncateDate(today)
	start := truncateDate(it.PurchasedAt)
	interval := it.BillingInterval
	if interval < 1 {
		interval = 1
	}
	unit := it.BillingUnit
	if unit == "" {
		unit = "month"
	}
	anchor := start
	if it.BillingAnchorDate != nil {
		anchor = truncateDate(*it.BillingAnchorDate)
	}

	k0, b0, b1 := alignAnchorForStart(anchor, start, interval, unit)
	basePrice := centsToFloat(it.PriceCents)

	cutoff := today
	if it.Status == "retired" && it.RetiredAt != nil {
		cutoff = truncateDate(*it.RetiredAt)
	}

	var effectivePaidTo *time.Time
	if !it.AutoRenew {
		pu := b1
		if it.PaidUntil != nil {
			pu = truncateDate(*it.PaidUntil)
		}
		effectivePaidTo = &pu
	}

	charges := make([]recurringCharge, 0, 12)
	var nextBilling *time.Time

	if it.AutoRenew {
		// Period 0: [start, b1) (prorated if b0 < start, full if b0 == start)
		if !start.After(cutoff) {
			fullDays := daysBetween(b0, b1)
			actualDays := daysBetween(start, b1)
			prorated := b0.Before(start)
			ratio := 1.0
			if prorated && fullDays > 0 && actualDays > 0 && actualDays < fullDays {
				ratio = float64(actualDays) / float64(fullDays)
			} else {
				prorated = false
			}
			charges = append(charges, recurringCharge{
				Date:           start,
				PeriodStart:    start,
				PeriodEnd:      b1,
				Prorated:       prorated,
				Ratio:          ratio,
				OriginalAmount: round2(basePrice * ratio),
			})

			// Subsequent full periods starting at b1, b2, ...
			for step := 1; step <= maxRecurringCycles; step++ {
				cur := addBillingCycles(anchor, interval, unit, k0+step)
				nxt := addBillingCycles(anchor, interval, unit, k0+step+1)
				if cur.After(cutoff) {
					c := cur
					nextBilling = &c
					break
				}
				charges = append(charges, recurringCharge{
					Date:           cur,
					PeriodStart:    cur,
					PeriodEnd:      nxt,
					Prorated:       false,
					Ratio:          1.0,
					OriginalAmount: basePrice,
				})
			}
		} else {
			// Subscription starts in the future: 0 billed charges so far; next billing is start.
			s := start
			nextBilling = &s
		}
	} else {
		// Non-auto-renewing fixed-term subscription: single term [start, paid_until)
		// with one lump-sum payment of basePrice on `start` (no recurring cycle needed).
		pu := *effectivePaidTo
		if !start.After(cutoff) {
			termEnd := pu
			if !termEnd.After(start) {
				termEnd = start.AddDate(0, 0, 1)
			}
			charges = append(charges, recurringCharge{
				Date:           start,
				PeriodStart:    start,
				PeriodEnd:      termEnd,
				Prorated:       false,
				Ratio:          1.0,
				OriginalAmount: basePrice,
			})
		}
		puCopy := pu
		nextBilling = &puCopy
	}

	// Derive time-inferred billing status & ongoing flag automatically from dates.
	if it.Status == "retired" {
		return recurringSchedule{
			Charges:         charges,
			EffectivePaidTo: effectivePaidTo,
			BillingStatus:   "none",
			IsOngoing:       false,
		}
	}

	// Future start date -> upcoming (not started yet, no ongoing cost).
	if start.After(today) {
		s := start
		diff := daysBetween(today, start)
		return recurringSchedule{
			Charges:         charges,
			NextBillingDate: &s,
			BillingDaysLeft: &diff,
			BillingStatus:   "upcoming",
			EffectivePaidTo: effectivePaidTo,
			IsOngoing:       false,
		}
	}

	status := "active"
	var daysLeftPtr *int
	isOngoing := true

	if nextBilling != nil {
		diff := daysBetween(today, *nextBilling)
		daysLeftPtr = &diff
		if it.AutoRenew {
			if diff <= 7 {
				status = "renewing_soon"
			} else {
				status = "active"
			}
		} else {
			switch {
			case diff < 0:
				status = "expired"
				isOngoing = false
			case diff <= 30:
				status = "expiring_soon"
			default:
				status = "active"
			}
		}
	}

	return recurringSchedule{
		Charges:         charges,
		NextBillingDate: nextBilling,
		BillingDaysLeft: daysLeftPtr,
		BillingStatus:   status,
		EffectivePaidTo: effectivePaidTo,
		IsOngoing:       isOngoing,
	}
}

// inferBillingCycle infers the best human-friendly billing cycle (N years, N months,
// or exact N days) from a [start, end) date range. Matches whole years/months within
// ±3 days (handling leap years and inclusive end dates like Jan 1 ~ Dec 31).
func inferBillingCycle(start, end time.Time) (int32, string) {
	start = truncateDate(start)
	end = truncateDate(end)
	days := daysBetween(start, end)
	if days <= 0 {
		return 1, "month"
	}

	// 1. Check whole years (N >= 1)
	approxYears := int(math.Round(float64(days) / 365.2425))
	if approxYears >= 1 {
		target := addMonthsAnchored(start, approxYears*12)
		diff := daysBetween(target, end)
		if diff < 0 {
			diff = -diff
		}
		if diff <= 3 {
			return int32(approxYears), "year"
		}
	}

	// 2. Check whole months (N >= 1)
	rawMonths := (end.Year()-start.Year())*12 + int(end.Month()-start.Month())
	bestM := 0
	bestDiff := 4
	for _, cand := range []int{rawMonths - 1, rawMonths, rawMonths + 1} {
		if cand < 1 {
			continue
		}
		target := addMonthsAnchored(start, cand)
		diff := daysBetween(target, end)
		if diff < 0 {
			diff = -diff
		}
		if diff < bestDiff {
			bestDiff = diff
			bestM = cand
		}
	}
	if bestM >= 1 && bestDiff <= 3 {
		if bestM%12 == 0 {
			return int32(bestM / 12), "year"
		}
		return int32(bestM), "month"
	}

	if days > 3650 {
		days = 3650
	}
	return int32(days), "day"
}

// computeFixedTermRates computes daily, monthly, and yearly amortized rates for
// a non-auto-renewing subscription spanning [start, end).
func computeFixedTermRates(convertedPrice float64, start, end time.Time) (daily, monthly, yearly float64) {
	if convertedPrice <= 0 {
		return 0, 0, 0
	}
	start = truncateDate(start)
	end = truncateDate(end)
	termDays := daysBetween(start, end)
	if termDays < 1 {
		termDays = 1
	}
	iv, unit := inferBillingCycle(start, end)
	switch unit {
	case "year":
		yearly = convertedPrice / float64(iv)
		monthly = yearly / 12
		daily = yearly / 365
		return daily, monthly, yearly
	case "month":
		monthly = convertedPrice / float64(iv)
		yearly = monthly * 12
		daily = yearly / 365
		return daily, monthly, yearly
	default:
		daily = convertedPrice / float64(termDays)
		monthly = daily * 30
		yearly = daily * 365
		return daily, monthly, yearly
	}
}

// computeRecurringPeriodRates computes exact daily, monthly, and yearly rates
// from a converted per-cycle price.
func computeRecurringPeriodRates(convertedCyclePrice float64, interval int32, unit string) (daily, monthly, yearly float64) {
	if convertedCyclePrice <= 0 {
		return 0, 0, 0
	}
	if interval < 1 {
		interval = 1
	}
	iv := float64(interval)
	switch unit {
	case "day":
		daily = convertedCyclePrice / iv
		monthly = daily * 30
		yearly = daily * 365
	case "year":
		yearly = convertedCyclePrice / iv
		monthly = yearly / 12
		daily = yearly / 365
	default: // "month"
		monthly = convertedCyclePrice / iv
		yearly = monthly * 12
		daily = yearly / 365
	}
	return daily, monthly, yearly
}
