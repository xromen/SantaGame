package main

import (
	"crypto/rand"
	"math/big"
)

func randomAssignment(ids []string, exclusions map[string]map[string]bool) (map[string]string, bool, error) {
	preferences := make(map[string][]string, len(ids))
	for _, giver := range ids {
		for _, recipient := range ids {
			if giver != recipient && !exclusions[giver][recipient] {
				preferences[giver] = append(preferences[giver], recipient)
			}
		}
		if err := secureShuffle(preferences[giver]); err != nil {
			return nil, false, err
		}
	}
	order := append([]string(nil), ids...)
	if err := secureShuffle(order); err != nil {
		return nil, false, err
	}
	matchedRecipient := make(map[string]string, len(ids))
	var assign func(string, map[string]bool) bool
	assign = func(giver string, seen map[string]bool) bool {
		for _, recipient := range preferences[giver] {
			if seen[recipient] {
				continue
			}
			seen[recipient] = true
			previous, occupied := matchedRecipient[recipient]
			if !occupied || assign(previous, seen) {
				matchedRecipient[recipient] = giver
				return true
			}
		}
		return false
	}
	for _, giver := range order {
		if !assign(giver, make(map[string]bool, len(ids))) {
			return nil, false, nil
		}
	}
	pairs := make(map[string]string, len(ids))
	for recipient, giver := range matchedRecipient {
		pairs[giver] = recipient
	}
	return pairs, len(pairs) == len(ids), nil
}

func secureShuffle[T any](values []T) error {
	for i := len(values) - 1; i > 0; i-- {
		j, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return err
		}
		index := int(j.Int64())
		values[i], values[index] = values[index], values[i]
	}
	return nil
}
