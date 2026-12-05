package machine

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// Poll asks the vinculum for the next Op for the link with the token.
type Poll struct {
	Token string `json:"token"`
}

// Work is an Op for a link to do.
type Work struct {
	ID string `json:"id"`
	Op Op     `json:"op"`
}

// Done is what came of a Work.
type Done struct {
	Token  string `json:"token"`
	ID     string `json:"id"`
	Result Result `json:"result"`
}

// The link's endpoints of the vinculum. A poll is answered with a Work, or
// with no content when there was none for a while, or as gone when the
// vinculum has no link with the token.
const (
	PollPath = "/v1/link/poll"
	DonePath = "/v1/link/done"
)

// Post sends a request to the vinculum and decodes a JSON answer into out. It
// returns the HTTP status, or an error when the vinculum was not reached.
type Post func(ctx context.Context, path string, in, out any) (int, error)

// GiveUp is how long Serve goes on without the vinculum.
const GiveUp = 2 * time.Minute

// Serve does on this machine what the vinculum asks of the link with the
// token, until ctx ends, the vinculum has no such link any more, or it is
// not reached for GiveUp.
func Serve(ctx context.Context, token string, post Post) error {
	var lost time.Time
	for ctx.Err() == nil {
		var work Work
		status, err := post(ctx, PollPath, Poll{Token: token}, &work)
		switch {
		case ctx.Err() != nil:
		case err != nil || status >= 500:
			if lost.IsZero() {
				lost = time.Now()
			}
			if time.Since(lost) > GiveUp {
				return fmt.Errorf("the vinculum was not reached for %s", GiveUp)
			}
			pause(ctx, time.Second)
			continue
		case status == http.StatusOK:
			go func() {
				done := Done{Token: token, ID: work.ID, Result: Do(ctx, work.Op)}
				// The vinculum waits for this: a failure to say it is
				// tried again for a while.
				for try := 0; try < 30 && ctx.Err() == nil; try++ {
					if status, err := post(ctx, DonePath, done, nil); err == nil && status < 500 {
						return
					}
					pause(ctx, time.Second)
				}
			}()
		case status == http.StatusNoContent:
		case status == http.StatusGone:
			return nil
		default:
			return fmt.Errorf("the vinculum answered a poll with %d", status)
		}
		lost = time.Time{}
	}
	return nil
}

func pause(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
