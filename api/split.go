package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
)

// splitAmounts turns what each person ordered (own, exact amounts in piasters)
// into what each person pays, in piasters:
//
//	extras = total - delivery - sum(own)   (tax + service - discounts)
//	owes_i = own_i + extras*own_i/sum(own) + delivery/n
//
// Leftover piasters from flooring go one each to the largest shares, so the
// result always adds up to total exactly.
func splitAmounts(own []*big.Rat, total, delivery int64) ([]int64, error) {
	if total <= 0 {
		return nil, errors.New("the total must be more than 0")
	}
	if delivery < 0 || delivery > total {
		return nil, errors.New("the delivery fee doesn't fit the total")
	}
	sum := new(big.Rat)
	n := 0
	for _, o := range own {
		if o.Sign() > 0 {
			sum.Add(sum, o)
			n++
		}
	}
	if n == 0 {
		return nil, errors.New("nothing has a price yet")
	}
	extras := new(big.Rat).Sub(big.NewRat(total-delivery, 1), sum)
	deliveryEach := big.NewRat(delivery, int64(n))

	exact := make([]*big.Rat, len(own))
	out := make([]int64, len(own))
	var floored int64
	for i, o := range own {
		exact[i] = new(big.Rat)
		if o.Sign() <= 0 {
			continue
		}
		v := new(big.Rat).Set(o)
		v.Add(v, new(big.Rat).Quo(new(big.Rat).Mul(extras, o), sum))
		v.Add(v, deliveryEach)
		if v.Sign() < 0 {
			return nil, errors.New("the prices add up to much more than the total")
		}
		exact[i] = v
		out[i] = new(big.Int).Quo(v.Num(), v.Denom()).Int64()
		floored += out[i]
	}

	order := make([]int, 0, len(own))
	for i := range own {
		if own[i].Sign() > 0 {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return exact[order[a]].Cmp(exact[order[b]]) > 0 })
	for left := total - floored; left > 0; {
		for _, i := range order {
			if left == 0 {
				break
			}
			out[i]++
			left--
		}
	}
	return out, nil
}

// lineShares divides a line's cost (qty * unit price) between its written names.
// Names with their own quantity pay for that many; the remaining cost is split
// equally between names without a quantity. If every name has a quantity, the
// cost is split in proportion to those quantities.
func lineShares(l *Line, unit *big.Rat) []*big.Rat {
	units := func(n int) *big.Rat { return new(big.Rat).Mul(unit, big.NewRat(int64(n), 1)) }
	cost := units(l.Qty)
	out := make([]*big.Rat, len(l.Names))
	given, without := 0, 0
	for _, n := range l.Names {
		if n.Qty > 0 {
			given += n.Qty
		} else {
			without++
		}
	}
	if without == 0 {
		for i, n := range l.Names {
			out[i] = new(big.Rat).Quo(new(big.Rat).Mul(cost, big.NewRat(int64(n.Qty), 1)), big.NewRat(int64(given), 1))
		}
		return out
	}
	rest := new(big.Rat).Sub(cost, units(given))
	if rest.Sign() < 0 {
		rest.SetInt64(0)
	}
	each := new(big.Rat).Quo(rest, big.NewRat(int64(without), 1))
	for i, n := range l.Names {
		if n.Qty > 0 {
			out[i] = units(n.Qty)
		} else {
			out[i] = new(big.Rat).Set(each)
		}
	}
	return out
}

// PriceMap holds exact unit prices in piasters. A receipt line of 3 for 100 EGP
// is 10000/3 piasters each, so prices are rationals, not rounded integers.
// Whole prices are stored as JSON numbers (as older orders have them), others
// as "num/den" strings.
type PriceMap map[string]*big.Rat

func (m PriceMap) MarshalJSON() ([]byte, error) {
	raw := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		if v.IsInt() {
			raw[k] = json.RawMessage(v.Num().String())
		} else {
			b, _ := json.Marshal(v.String())
			raw[k] = b
		}
	}
	return json.Marshal(raw)
}

func (m *PriceMap) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	out := make(PriceMap, len(raw))
	for k, v := range raw {
		s := string(v)
		if len(s) > 0 && s[0] == '"' {
			if err := json.Unmarshal(v, &s); err != nil {
				return err
			}
		}
		r, ok := new(big.Rat).SetString(s)
		if !ok {
			return fmt.Errorf("bad price %s for %q", v, k)
		}
		out[k] = r
	}
	*m = out
	return nil
}

// piasters converts an EGP amount to piasters.
func piasters(egp float64) int64 { return int64(math.Round(egp * 100)) }

// egp formats piasters as "83.37".
func egp(p int64) string {
	sign := ""
	if p < 0 {
		sign, p = "-", -p
	}
	return fmt.Sprintf("%s%d.%02d", sign, p/100, p%100)
}
