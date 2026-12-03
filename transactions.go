package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

var wib = time.FixedZone("WIB", 7*60*60)

func transactionDay(created int64) string {
	if created <= 0 {
		created = now()
	}
	return time.UnixMilli(created).In(wib).Format("02012006")
}

func nextTransactionNo(s *State, created int64) string {
	day := transactionDay(created)
	if s.TransactionCounters == nil {
		s.TransactionCounters = map[string]int{}
	}
	if s.TransactionCounters[day] == 0 {
		prefix := "TRX-" + day
		for _, saved := range s.Orders {
			if strings.HasPrefix(saved.TransactionNo, prefix) {
				n, err := strconv.Atoi(strings.TrimPrefix(saved.TransactionNo, prefix))
				if err == nil && n > s.TransactionCounters[day] {
					s.TransactionCounters[day] = n
				}
			}
		}
	}
	s.TransactionCounters[day]++
	return fmt.Sprintf("TRX-%s%02d", day, s.TransactionCounters[day])
}

func assignMissingTransactionNumbers(s *State) {
	if s.TransactionCounters == nil {
		s.TransactionCounters = map[string]int{}
	}
	orders := make([]*SavedOrder, 0, len(s.Orders))
	for _, saved := range s.Orders {
		orders = append(orders, saved)
		if strings.HasPrefix(saved.TransactionNo, "TRX-") && len(saved.TransactionNo) > 12 {
			day := saved.TransactionNo[4:12]
			n, err := strconv.Atoi(saved.TransactionNo[12:])
			if err == nil && n > s.TransactionCounters[day] {
				s.TransactionCounters[day] = n
			}
		}
	}
	sort.Slice(orders, func(i, j int) bool {
		if orders[i].Created == orders[j].Created {
			return orders[i].ID < orders[j].ID
		}
		return orders[i].Created < orders[j].Created
	})
	for _, saved := range orders {
		if saved.TransactionNo == "" {
			saved.TransactionNo = nextTransactionNo(s, saved.Created)
		}
	}
}
