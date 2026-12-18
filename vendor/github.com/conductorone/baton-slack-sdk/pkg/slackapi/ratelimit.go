package slackapi

import (
	"errors"
	"time"

	v2 "github.com/conductorone/baton-sdk/pb/c1/connector/v2"
	"github.com/conductorone/baton-sdk/pkg/annotations"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	defaultRateLimitRetryAfter = 30 * time.Second
	rateLimitOverrideWait      = 60 * time.Second
)

// IsRateLimited reports whether annos holds a RateLimitDescription with STATUS_OVERLIMIT.
func IsRateLimited(annos *annotations.Annotations) bool {
	if annos == nil {
		return false
	}
	rl := &v2.RateLimitDescription{}
	ok, err := annos.Pick(rl)
	if err != nil || !ok {
		return false
	}
	return rl.GetStatus() == v2.RateLimitDescription_STATUS_OVERLIMIT
}

// RateLimitOverride returns an over-limit description with a 60s wait, for
// calls where Slack's Retry-After is too short to make progress, such as
// users.info in a per-member loop.
func RateLimitOverride() *v2.RateLimitDescription {
	return rateLimitDescription(rateLimitOverrideWait)
}

// WrapErrorWithRateLimitOverride re-wraps err as Unavailable with the 60s wait
// on both the gRPC status details (for the SDK retry) and annos (for SyncOpResults).
func WrapErrorWithRateLimitOverride(err error, annos *annotations.Annotations) error {
	rlDesc := RateLimitOverride()
	if annos != nil {
		annos.WithRateLimiting(rlDesc)
	}
	return wrapErrorWithRateLimitDetails(codes.Unavailable, "rate limited", rlDesc, err)
}

func wrapErrorWithRateLimitDetails(code codes.Code, msg string, rlDesc *v2.RateLimitDescription, err error) error {
	st := status.New(code, msg)
	if rlDesc != nil {
		st, _ = st.WithDetails(rlDesc)
	}
	return errors.Join(st.Err(), err)
}

func rateLimitDescription(retryAfter time.Duration) *v2.RateLimitDescription {
	return &v2.RateLimitDescription{
		Status:    v2.RateLimitDescription_STATUS_OVERLIMIT,
		Remaining: 0,
		ResetAt:   timestamppb.New(time.Now().Add(retryAfter)),
	}
}
