package rudy_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/kywk/rudy"
)

func TestErrorKinds(t *testing.T) {
	kinds := []rudy.ErrorKind{
		rudy.InvalidConfig, rudy.InvalidRequest, rudy.AuthenticationFailed,
		rudy.PermissionDenied, rudy.EndpointDenied, rudy.UnsupportedCapability,
		rudy.RateLimited, rudy.QuotaExceeded, rudy.Timeout, rudy.Unavailable,
		rudy.InvalidResponse, rudy.VerificationFailed, rudy.UnknownOutcome,
	}
	for i, kind := range kinds {
		wrapped := fmt.Errorf("operation: %w", &rudy.Error{Kind: kind})
		for j, target := range kinds {
			if errors.Is(wrapped, target) != (i == j) {
				t.Errorf("kind %d matched incorrectly against %d", i, j)
			}
		}
	}
}

func TestSourceDetails(t *testing.T) {
	delay := time.Duration(0)
	original := &rudy.Error{Kind: rudy.RateLimited, HTTPStatus: 429, SourceCode: "limit", TraceID: "sample", RetryAfter: &delay}
	err := fmt.Errorf("query: %w", original)
	var detail *rudy.Error
	if !errors.As(err, &detail) || detail != original || detail.RetryAfter == nil || *detail.RetryAfter != 0 {
		t.Fatal("lost source details or explicit zero delay")
	}
	if err.Error() != "query: rudy: RateLimited" {
		t.Fatal("unexpected diagnostic text")
	}
}
