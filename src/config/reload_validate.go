package config

// Prepare-phase validators for the reload registry (task 05). They vet a
// candidate value before anything is swapped: an invalid value aborts the
// whole reload and the previous config keeps serving. They intentionally
// mirror what the getters tolerate (empty = unset, so empty always passes).

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

func notEmptyValue(value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("value must not be empty")
	}

	return nil
}

func parseBoolValue(value string) error {
	if strings.TrimSpace(value) == "" {
		return nil
	}

	if _, err := strconv.ParseBool(value); err != nil {
		return fmt.Errorf("%q is not a boolean", value)
	}

	return nil
}

func positiveIntValue(value string) error {
	number, err := parseIntValue(value)
	if err != nil {
		return err
	}
	if number <= 0 {
		return fmt.Errorf("%q must be greater than 0", value)
	}

	return nil
}

func nonNegativeIntValue(value string) error {
	number, err := parseIntValue(value)
	if err != nil {
		return err
	}
	if number < 0 {
		return fmt.Errorf("%q must not be negative", value)
	}

	return nil
}

func parseIntValue(value string) (int, error) {
	if strings.TrimSpace(value) == "" {
		return 0, nil
	}

	number, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%q is not an integer", value)
	}

	return number, nil
}

func parseDurationValue(value string) error {
	if strings.TrimSpace(value) == "" {
		return nil
	}

	if _, err := time.ParseDuration(value); err != nil {
		return fmt.Errorf("%q is not a duration (e.g. 15m)", value)
	}

	return nil
}

func oneOf(allowed ...string) func(string) error {
	return func(value string) error {
		if strings.TrimSpace(value) == "" {
			return nil
		}

		for _, option := range allowed {
			if strings.EqualFold(value, option) {
				return nil
			}
		}

		return fmt.Errorf("%q is not one of %s", value, strings.Join(allowed, ", "))
	}
}
