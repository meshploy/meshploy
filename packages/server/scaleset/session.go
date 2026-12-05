package scaleset

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
)

// Session is a listener's hold on a scale set's message queue. GitHub allows
// one per scale set at a time.
type Session struct {
	c          *Client
	scaleSetID int

	mu    sync.Mutex
	state sessionState
	poll  *http.Client
}

// OpenSession starts a message session for a scale set, named for its owner
// (the listener, so a conflict says who holds it). Its first statistics are
// the scale set's state now, before any message.
func (c *Client) OpenSession(ctx context.Context, scaleSetID int, owner string) (*Session, error) {
	var st sessionState
	err := c.service(ctx, "open session", http.MethodPost, fmt.Sprintf("%s/%d/sessions", scaleSetPath, scaleSetID), nil,
		sessionState{OwnerName: owner}, http.StatusOK, &st)
	var e *Error
	if errors.As(err, &e) && e.Status == http.StatusConflict {
		return nil, ErrSessionConflict
	}
	if err != nil {
		return nil, err
	}
	poll := *c.http
	poll.Timeout = PollTimeout
	return &Session{c: c, scaleSetID: scaleSetID, state: st, poll: &poll}, nil
}

// Statistics is the scale set's state when the session opened.
func (s *Session) Statistics() *Statistics {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state.Statistics
}

func (s *Session) current() sessionState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// refresh renews the session's queue token, unless another call already has.
func (s *Session) refresh(ctx context.Context, expired sessionState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.QueueAccessToken != expired.QueueAccessToken {
		return nil
	}
	var st sessionState
	if err := s.c.service(ctx, "refresh session", http.MethodPatch,
		fmt.Sprintf("%s/%d/sessions/%s", scaleSetPath, s.scaleSetID, s.state.SessionID), nil, nil, http.StatusOK, &st); err != nil {
		return err
	}
	s.state = st
	return nil
}

// withRefresh runs op, and once more after renewing the queue token if it had
// expired.
func (s *Session) withRefresh(ctx context.Context, op func(sessionState) error) error {
	st := s.current()
	err := op(st)
	if !errors.Is(err, errQueueTokenExpired) {
		return err
	}
	if err := s.refresh(ctx, st); err != nil {
		return fmt.Errorf("refresh session: %w", err)
	}
	return op(s.current())
}

// Next long-polls for the next batch after lastID, telling GitHub the pool's
// maximum. It returns nil, nil when the poll ended with nothing new: poll
// again at once.
func (s *Session) Next(ctx context.Context, lastID, maxCapacity int) (*Message, error) {
	var msg *Message
	err := s.withRefresh(ctx, func(st sessionState) error {
		var err error
		msg, err = s.next(ctx, st, lastID, maxCapacity)
		return err
	})
	return msg, err
}

func (s *Session) next(ctx context.Context, st sessionState, lastID, maxCapacity int) (*Message, error) {
	u, err := url.Parse(st.MessageQueueURL)
	if err != nil {
		return nil, fmt.Errorf("message queue URL: %w", err)
	}
	if lastID > 0 {
		q := u.Query()
		q.Set("lastMessageId", strconv.Itoa(lastID))
		u.RawQuery = q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json; api-version="+apiVersion)
	req.Header.Set("Authorization", "Bearer "+st.QueueAccessToken)
	req.Header.Set(maxCapacityHeader, strconv.Itoa(maxCapacity))
	resp, err := s.poll.Do(req)
	if err != nil {
		return nil, fmt.Errorf("poll: %w", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusAccepted:
		return nil, nil
	case http.StatusUnauthorized:
		return nil, errQueueTokenExpired
	case http.StatusOK:
		return decodeMessage(resp)
	default:
		return nil, readError("poll", resp)
	}
}

// decodeMessage reads a batch: its statistics, and its job messages, which
// GitHub sends as a JSON array inside a string. Kinds Meshploy does not know
// are skipped.
func decodeMessage(resp *http.Response) (*Message, error) {
	var raw struct {
		MessageID   int         `json:"messageId"`
		MessageType string      `json:"messageType"`
		Body        string      `json:"body"`
		Statistics  *Statistics `json:"statistics"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("poll: read message: %w", err)
	}
	if raw.MessageType != "RunnerScaleSetJobMessages" {
		return nil, fmt.Errorf("poll: unexpected message type %q", raw.MessageType)
	}
	msg := &Message{ID: raw.MessageID, Statistics: raw.Statistics}
	if raw.Body == "" {
		return msg, nil
	}
	var jobs []Job
	if err := json.Unmarshal([]byte(raw.Body), &jobs); err != nil {
		return nil, fmt.Errorf("poll: read job messages: %w", err)
	}
	for _, j := range jobs {
		switch j.Kind {
		case JobAvailable, JobAssigned, JobStarted, JobCompleted:
			msg.Jobs = append(msg.Jobs, j)
		}
	}
	return msg, nil
}

// AcquireJobs takes the jobs GitHub offered this scale set (JobAvailable)
// for its runners. A job offered and not acquired stays unassigned. It
// returns the ids GitHub gave the scale set; asking twice for one changes
// nothing.
func (s *Session) AcquireJobs(ctx context.Context, requestIDs []int64) ([]int64, error) {
	if len(requestIDs) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(requestIDs)
	if err != nil {
		return nil, err
	}
	var got []int64
	err = s.withRefresh(ctx, func(st sessionState) error {
		admin, err := s.c.adminConnection(ctx)
		if err != nil {
			return err
		}
		u := serviceURL(admin.url, fmt.Sprintf("%s/%d/acquirejobs", scaleSetPath, s.scaleSetID), nil)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		// The queue's token, not the admin one: jobs are acquired for a session.
		req.Header.Set("Authorization", "Bearer "+st.QueueAccessToken)
		resp, err := s.c.http.Do(req)
		if err != nil {
			return fmt.Errorf("acquire jobs: %w", err)
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusOK:
			var out struct {
				Value []int64 `json:"value"`
			}
			b, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(bytes.TrimPrefix(b, []byte("\xef\xbb\xbf")), &out); err != nil {
				return fmt.Errorf("acquire jobs: read answer: %w", err)
			}
			got = out.Value
			return nil
		case http.StatusUnauthorized:
			return errQueueTokenExpired
		default:
			return readError("acquire jobs", resp)
		}
	})
	return got, err
}

// Ack removes a handled batch from the queue. A batch not acknowledged comes
// back on the next poll, so acknowledge only once what it said is saved.
func (s *Session) Ack(ctx context.Context, messageID int) error {
	return s.withRefresh(ctx, func(st sessionState) error {
		u, err := url.Parse(st.MessageQueueURL)
		if err != nil {
			return err
		}
		u.Path = fmt.Sprintf("%s/%d", u.Path, messageID)
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), bytes.NewReader(nil))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+st.QueueAccessToken)
		resp, err := s.c.http.Do(req)
		if err != nil {
			return fmt.Errorf("acknowledge: %w", err)
		}
		defer resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusNoContent:
			return nil
		case http.StatusUnauthorized:
			return errQueueTokenExpired
		default:
			return readError("acknowledge", resp)
		}
	})
}

// Close ends the session, so another listener may open one at once.
func (s *Session) Close(ctx context.Context) error {
	st := s.current()
	return s.c.service(ctx, "close session", http.MethodDelete,
		fmt.Sprintf("%s/%d/sessions/%s", scaleSetPath, s.scaleSetID, st.SessionID), nil, nil, http.StatusNoContent, nil)
}
