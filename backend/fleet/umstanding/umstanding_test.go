// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package umstanding

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"

	"github.com/devicechain-io/dc-fleet/commitpoint"
)

const (
	issuer  = "https://provider.example/um"
	token   = "test-token"
	incA    = "inc1.a"
	incB    = "inc1.b"
	sidAda  = "00000000-0000-4000-8000-00000000000a"
	sidAda2 = "00000000-0000-4000-8000-0000000000a2"
	sidBob  = "00000000-0000-4000-8000-00000000000b"
)

var (
	ada  = commitpoint.Session{Issuer: issuer, Subject: "ada@example.com", Incarnation: incA, Sid: sidAda}
	ada2 = commitpoint.Session{Issuer: issuer, Subject: "ada@example.com", Incarnation: incA, Sid: sidAda2}
	bob  = commitpoint.Session{Issuer: issuer, Subject: "bob@example.com", Incarnation: incB, Sid: sidBob}
)

// row is one identitySessionStanding answer as the server writes it.
type row struct {
	Principal   string  `json:"principal"`
	Sid         string  `json:"sid"`
	Qualifies   bool    `json:"qualifies"`
	Incarnation *string `json:"incarnation"`
}

func str(s string) *string { return &s }

// um is a fake admin plane. It checks every request the way the real one admits the fleet
// manager's (its token and exactly its document), then answers with answer.
type um struct {
	t        *testing.T
	mu       sync.Mutex
	requests [][]pair
	answer   func(w http.ResponseWriter, asked []pair)
}

func (u *um) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	require.Equal(u.t, http.MethodPost, r.Method)
	require.Equal(u.t, "Bearer "+token, r.Header.Get("Authorization"))
	// Decoded with the server's own field names, not the client's pair type, and strictly: a
	// renamed or extra field is a request the real admin plane refuses.
	var req struct {
		Query     string `json:"query"`
		Variables struct {
			Sessions []struct {
				Principal string `json:"principal"`
				Sid       string `json:"sid"`
			} `json:"sessions"`
		} `json:"variables"`
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	require.NoError(u.t, dec.Decode(&req))
	require.Equal(u.t, auth.IdentitySessionStandingDocument, req.Query)
	require.NotEmpty(u.t, req.Variables.Sessions)
	require.LessOrEqual(u.t, len(req.Variables.Sessions), 10)
	asked := make([]pair, 0, len(req.Variables.Sessions))
	for _, s := range req.Variables.Sessions {
		require.NotEmpty(u.t, s.Principal)
		asked = append(asked, pair{Principal: s.Principal, Sid: s.Sid})
	}
	u.mu.Lock()
	u.requests = append(u.requests, asked)
	u.mu.Unlock()
	u.answer(w, asked)
}

// standing answers each pair asked with qualifies from stands and incarnation inc.
func standing(stands map[pair]string) func(http.ResponseWriter, []pair) {
	return func(w http.ResponseWriter, asked []pair) {
		rows := []row{}
		for _, p := range asked {
			r := row{Principal: p.Principal, Sid: p.Sid}
			if inc, ok := stands[p]; ok {
				r.Qualifies, r.Incarnation = true, str(inc)
			}
			rows = append(rows, r)
		}
		writeRows(w, rows)
	}
}

// all is every test session standing at its recorded incarnation.
var all = map[pair]string{p(ada): incA, p(ada2): incA, p(bob): incB}

// status answers rows that would stand, under code.
func status(code int) func(http.ResponseWriter, []pair) {
	return func(w http.ResponseWriter, asked []pair) {
		w.WriteHeader(code)
		standing(all)(w, asked)
	}
}

func writeRows(w http.ResponseWriter, rows []row) {
	_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"identitySessionStanding": rows}})
}

func p(s commitpoint.Session) pair { return pair{Principal: s.Subject, Sid: s.Sid} }

func serve(t *testing.T, answer func(http.ResponseWriter, []pair), opts ...Option) (*Client, *um) {
	t.Helper()
	u := &um{t: t, answer: answer}
	srv := httptest.NewTLSServer(u)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/admin/graphql", issuer, func(context.Context) (string, error) { return token, nil },
		append([]Option{WithRootCAs(roots(srv))}, opts...)...)
	require.NoError(t, err)
	return c, u
}

func roots(srv *httptest.Server) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return pool
}

func TestStands(t *testing.T) {
	// ada qualifies at her recorded incarnation; bob qualifies at another, so he was re-created
	// or reset since he approved; ada2 does not qualify.
	c, u := serve(t, standing(map[pair]string{p(ada): incA, p(bob): "inc1.other"}))
	out, err := c.SessionStanding(context.Background(), []commitpoint.Session{ada, bob, ada2})
	require.NoError(t, err)
	require.Equal(t, []commitpoint.SessionStanding{
		{Session: ada, Standing: true}, {Session: bob, Standing: false}, {Session: ada2, Standing: false},
	}, out)
	require.Equal(t, [][]pair{{p(ada), p(bob), p(ada2)}}, u.requests)
}

func TestOnePairAskedOnceAnsweredPerSession(t *testing.T) {
	// Two records of one sign-in under different incarnations share a pair: it is asked once,
	// and only the incarnation user-management names stands.
	old := ada
	old.Incarnation = "inc1.old"
	c, u := serve(t, standing(map[pair]string{p(ada): incA}))
	out, err := c.SessionStanding(context.Background(), []commitpoint.Session{old, ada, old})
	require.NoError(t, err)
	require.Equal(t, []commitpoint.SessionStanding{{Session: old, Standing: false}, {Session: ada, Standing: true}}, out)
	require.Equal(t, [][]pair{{p(ada)}}, u.requests)
}

func TestChunksAtTheServersLimit(t *testing.T) {
	var sessions []commitpoint.Session
	stands := map[pair]string{}
	for i := range 23 {
		s := commitpoint.Session{Issuer: issuer, Subject: fmt.Sprintf("p%d@example.com", i), Incarnation: incA, Sid: sidAda}
		sessions = append(sessions, s)
		stands[p(s)] = incA
	}
	c, u := serve(t, standing(stands))
	out, err := c.SessionStanding(context.Background(), sessions)
	require.NoError(t, err)
	require.Len(t, out, 23)
	for _, o := range out {
		require.True(t, o.Standing)
	}
	require.Len(t, u.requests, 3)
	require.Len(t, u.requests[0], pairsPerRequest)
	require.Len(t, u.requests[2], 3)
}

func TestNothingAskedAsksNothing(t *testing.T) {
	c, u := serve(t, standing(nil))
	out, err := c.SessionStanding(context.Background(), nil)
	require.NoError(t, err)
	require.Empty(t, out)
	require.Empty(t, u.requests)
}

// refused asserts the call failed as unavailable and gave no answer.
func refused(t *testing.T, out []commitpoint.SessionStanding, err error) {
	t.Helper()
	require.ErrorIs(t, err, ErrUnavailable)
	require.Nil(t, out)
}

func TestRefusals(t *testing.T) {
	asked := []commitpoint.Session{ada, bob}
	cases := map[string]func(http.ResponseWriter, []pair){
		// Each status answer carries rows that would stand, so only the status refuses it.
		"non-2xx":   status(http.StatusServiceUnavailable),
		"forbidden": status(http.StatusForbidden),
		"accepted":  status(http.StatusAccepted),
		"graphql error": func(w http.ResponseWriter, _ []pair) {
			_, _ = io.WriteString(w, `{"errors":[{"message":"forbidden"}],"data":null}`)
		},
		"graphql error beside rows": func(w http.ResponseWriter, _ []pair) {
			_, _ = io.WriteString(w, `{"errors":[{"message":"partial"}],"data":{"identitySessionStanding":[`+
				`{"principal":"ada@example.com","sid":"`+sidAda+`","qualifies":true,"incarnation":"`+incA+`"},`+
				`{"principal":"bob@example.com","sid":"`+sidBob+`","qualifies":true,"incarnation":"`+incB+`"}]}}`)
		},
		"no data": func(w http.ResponseWriter, _ []pair) { _, _ = io.WriteString(w, `{"data":null}`) },
		"no rows": func(w http.ResponseWriter, _ []pair) {
			_, _ = io.WriteString(w, `{"data":{"identitySessionStanding":null}}`)
		},
		"not json": func(w http.ResponseWriter, _ []pair) { _, _ = io.WriteString(w, `<html>`) },
		"missing session": func(w http.ResponseWriter, _ []pair) {
			writeRows(w, []row{{Principal: ada.Subject, Sid: ada.Sid, Qualifies: true, Incarnation: str(incA)}})
		},
		"duplicate session": func(w http.ResponseWriter, _ []pair) {
			writeRows(w, []row{
				{Principal: ada.Subject, Sid: ada.Sid, Qualifies: true, Incarnation: str(incA)},
				{Principal: ada.Subject, Sid: ada.Sid, Qualifies: true, Incarnation: str(incA)},
			})
		},
		"unknown principal": func(w http.ResponseWriter, _ []pair) {
			writeRows(w, []row{
				{Principal: ada.Subject, Sid: ada.Sid, Qualifies: true, Incarnation: str(incA)},
				{Principal: bob.Subject, Sid: bob.Sid, Qualifies: true, Incarnation: str(incB)},
				{Principal: "cy@example.com", Sid: sidBob, Qualifies: true, Incarnation: str(incB)},
			})
		},
		"unknown principal in place of one asked": func(w http.ResponseWriter, _ []pair) {
			writeRows(w, []row{
				{Principal: ada.Subject, Sid: ada.Sid, Qualifies: true, Incarnation: str(incA)},
				{Principal: "cy@example.com", Sid: sidBob, Qualifies: true, Incarnation: str(incB)},
			})
		},
		"qualifies without an incarnation": func(w http.ResponseWriter, _ []pair) {
			writeRows(w, []row{
				{Principal: ada.Subject, Sid: ada.Sid, Qualifies: true},
				{Principal: bob.Subject, Sid: bob.Sid, Qualifies: true, Incarnation: str(incB)},
			})
		},
		"does not qualify yet carries an incarnation": func(w http.ResponseWriter, _ []pair) {
			writeRows(w, []row{
				{Principal: ada.Subject, Sid: ada.Sid, Qualifies: false, Incarnation: str(incA)},
				{Principal: bob.Subject, Sid: bob.Sid, Qualifies: true, Incarnation: str(incB)},
			})
		},
		"row missing a field": func(w http.ResponseWriter, _ []pair) {
			_, _ = io.WriteString(w, `{"data":{"identitySessionStanding":[`+
				`{"principal":"ada@example.com","sid":"`+sidAda+`"},`+
				`{"principal":"bob@example.com","sid":"`+sidBob+`","qualifies":true,"incarnation":"`+incB+`"}]}}`)
		},
		"an error hidden by a second errors field": func(w http.ResponseWriter, _ []pair) {
			_, _ = io.WriteString(w, `{"errors":[{"message":"forbidden"}],"errors":[],"data":{"identitySessionStanding":[`+
				`{"principal":"ada@example.com","sid":"`+sidAda+`","qualifies":true,"incarnation":"`+incA+`"},`+
				`{"principal":"bob@example.com","sid":"`+sidBob+`","qualifies":true,"incarnation":"`+incB+`"}]}}`)
		},
		"an error hidden by a second field in another case": func(w http.ResponseWriter, _ []pair) {
			_, _ = io.WriteString(w, `{"errors":[{"message":"forbidden"}],"ERRORS":[],"data":{"identitySessionStanding":[`+
				`{"principal":"ada@example.com","sid":"`+sidAda+`","qualifies":true,"incarnation":"`+incA+`"},`+
				`{"principal":"bob@example.com","sid":"`+sidBob+`","qualifies":true,"incarnation":"`+incB+`"}]}}`)
		},
		"qualifies given twice": func(w http.ResponseWriter, _ []pair) {
			_, _ = io.WriteString(w, `{"data":{"identitySessionStanding":[`+
				`{"principal":"ada@example.com","sid":"`+sidAda+`","qualifies":false,"qualifies":true,"incarnation":"`+incA+`"},`+
				`{"principal":"bob@example.com","sid":"`+sidBob+`","qualifies":true,"incarnation":"`+incB+`"}]}}`)
		},
		"over the read cap": func(w http.ResponseWriter, _ []pair) {
			_, _ = io.WriteString(w, `{"data":{"identitySessionStanding":[`+
				`{"principal":"ada@example.com","sid":"`+sidAda+`","qualifies":true,"incarnation":"`+incA+`"},`+
				`{"principal":"bob@example.com","sid":"`+sidBob+`","qualifies":true,"incarnation":"`+incB+`"}]},`+
				`"extensions":{"pad":"`+strings.Repeat("x", maxResponseBytes)+`"}}`)
		},
	}
	for name, answer := range cases {
		t.Run(name, func(t *testing.T) {
			c, _ := serve(t, answer)
			out, err := c.SessionStanding(context.Background(), asked)
			refused(t, out, err)
		})
	}
}

func TestARedirectIsNotFollowed(t *testing.T) {
	// A 303 would be followed as a GET; the page it names answers rows that would stand.
	for _, code := range []int{http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			followed := false
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/elsewhere" {
					http.Redirect(w, r, "/elsewhere", code)
					return
				}
				followed = true
				standing(all)(w, []pair{p(ada)})
			}))
			t.Cleanup(srv.Close)
			c, err := New(srv.URL+"/admin/graphql", issuer, func(context.Context) (string, error) { return token, nil },
				WithRootCAs(roots(srv)))
			require.NoError(t, err)
			out, err := c.SessionStanding(context.Background(), []commitpoint.Session{ada})
			refused(t, out, err)
			require.False(t, followed)
		})
	}
}

func TestAMalformedSidNeverQualifies(t *testing.T) {
	// user-management never lets a malformed sid qualify; an answer that says it does is
	// refused rather than believed.
	odd := ada
	odd.Sid = "not-a-session-id"
	c, _ := serve(t, standing(map[pair]string{p(odd): incA}))
	out, err := c.SessionStanding(context.Background(), []commitpoint.Session{odd})
	refused(t, out, err)
}

func TestAnUntrustedCertificateIsRefused(t *testing.T) {
	u := &um{t: t, answer: standing(all)}
	srv := httptest.NewTLSServer(u)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, issuer, func(context.Context) (string, error) { return token, nil })
	require.NoError(t, err)
	out, err := c.SessionStanding(context.Background(), []commitpoint.Session{ada})
	refused(t, out, err)
	require.Empty(t, u.requests)
}

func TestTheReadIsCapped(t *testing.T) {
	// An answer that would parse and stand, but runs past the cap, is refused for its size,
	// and one that never ends is refused at the cap rather than read until the deadline.
	whole := func(w http.ResponseWriter, _ []pair) {
		_, _ = io.WriteString(w, `{"data":{"identitySessionStanding":[`+
			`{"principal":"ada@example.com","sid":"`+sidAda+`","qualifies":true,"incarnation":"`+incA+`"}]},`+
			`"extensions":{"pad":"`+strings.Repeat("x", maxResponseBytes)+`"}}`)
	}
	endless := func(w http.ResponseWriter, _ []pair) {
		_, _ = io.WriteString(w, `{"data":{"identitySessionStanding":[],"pad":"`)
		chunk := strings.Repeat("x", 4096)
		for range 1 << 20 {
			if _, err := io.WriteString(w, chunk); err != nil {
				return
			}
		}
	}
	for name, answer := range map[string]func(http.ResponseWriter, []pair){"whole": whole, "endless": endless} {
		t.Run(name, func(t *testing.T) {
			c, _ := serve(t, answer, WithTimeout(3*time.Second))
			out, err := c.SessionStanding(context.Background(), []commitpoint.Session{ada})
			refused(t, out, err)
			require.ErrorContains(t, err, "over")
		})
	}
}

func TestAWellFormedAnswerAtTheCapStands(t *testing.T) {
	// The counterweight to "over the read cap": an answer of exactly the cap is complete.
	c, _ := serve(t, func(w http.ResponseWriter, _ []pair) {
		head := `{"data":{"identitySessionStanding":[` +
			`{"principal":"ada@example.com","sid":"` + sidAda + `","qualifies":true,"incarnation":"` + incA + `"}]},` +
			`"extensions":{"pad":"`
		tail := `"}}`
		_, _ = io.WriteString(w, head+strings.Repeat("x", maxResponseBytes-len(head)-len(tail))+tail)
	})
	out, err := c.SessionStanding(context.Background(), []commitpoint.Session{ada})
	require.NoError(t, err)
	require.Equal(t, []commitpoint.SessionStanding{{Session: ada, Standing: true}}, out)
}

func TestARefusalInALaterRequestRefusesTheWholeCall(t *testing.T) {
	var sessions []commitpoint.Session
	stands := map[pair]string{}
	for i := range 11 {
		s := commitpoint.Session{Issuer: issuer, Subject: fmt.Sprintf("p%d@example.com", i), Incarnation: incA, Sid: sidAda}
		sessions = append(sessions, s)
		stands[p(s)] = incA
	}
	n := 0
	c, _ := serve(t, func(w http.ResponseWriter, asked []pair) {
		n++
		if n == 2 {
			http.Error(w, "no", http.StatusInternalServerError)
			return
		}
		standing(stands)(w, asked)
	})
	out, err := c.SessionStanding(context.Background(), sessions)
	refused(t, out, err)
}

func TestTimeout(t *testing.T) {
	// The caller's context has no deadline: the client's own bound ends the call, well before
	// the server would have answered.
	release := make(chan struct{})
	c, _ := serve(t, func(w http.ResponseWriter, asked []pair) {
		select {
		case <-release:
		case <-time.After(2 * time.Second):
		}
		standing(map[pair]string{p(ada): incA})(w, asked)
	}, WithTimeout(100*time.Millisecond))
	t.Cleanup(func() { close(release) })
	start := time.Now()
	out, err := c.SessionStanding(context.Background(), []commitpoint.Session{ada})
	refused(t, out, err)
	require.Less(t, time.Since(start), time.Second)
}

func TestTheCallersDeadlineIsKept(t *testing.T) {
	release := make(chan struct{})
	c, _ := serve(t, func(w http.ResponseWriter, asked []pair) {
		select {
		case <-release:
		case <-time.After(2 * time.Second):
		}
		standing(map[pair]string{p(ada): incA})(w, asked)
	})
	t.Cleanup(func() { close(release) })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	out, err := c.SessionStanding(ctx, []commitpoint.Session{ada})
	refused(t, out, err)
	require.Less(t, time.Since(start), time.Second)
}

func TestTooLate(t *testing.T) {
	// The answer arrives whole, but the client's clock says the deadline passed while it was
	// read: it is not used.
	c, _ := serve(t, standing(map[pair]string{p(ada): incA}))
	c.now = func() time.Time { return time.Now().Add(time.Hour) }
	out, err := c.SessionStanding(context.Background(), []commitpoint.Session{ada})
	refused(t, out, err)
}

func TestRefusedBeforeAsking(t *testing.T) {
	foreign := ada
	foreign.Issuer = "https://elsewhere.example/um"
	noSubject := ada
	noSubject.Subject = ""
	tooMany := make([]commitpoint.Session, maxSessions+1)
	for i := range tooMany {
		tooMany[i] = commitpoint.Session{Issuer: issuer, Subject: fmt.Sprintf("p%d@example.com", i), Incarnation: incA, Sid: sidAda}
	}
	for name, sessions := range map[string][]commitpoint.Session{
		"another issuer": {ada, foreign},
		"no subject":     {noSubject},
		"too many":       tooMany,
	} {
		t.Run(name, func(t *testing.T) {
			c, u := serve(t, standing(map[pair]string{p(ada): incA}))
			out, err := c.SessionStanding(context.Background(), sessions)
			refused(t, out, err)
			require.Empty(t, u.requests)
		})
	}
}

func TestNoToken(t *testing.T) {
	for name, source := range map[string]TokenSource{
		// A token beside the error is not used either.
		"error": func(context.Context) (string, error) { return token, errors.New("no mint") },
		"empty": func(context.Context) (string, error) { return "", nil },
	} {
		t.Run(name, func(t *testing.T) {
			u := &um{t: t, answer: standing(map[pair]string{p(ada): incA})}
			srv := httptest.NewTLSServer(u)
			t.Cleanup(srv.Close)
			c, err := New(srv.URL, issuer, source, WithRootCAs(roots(srv)))
			require.NoError(t, err)
			out, err := c.SessionStanding(context.Background(), []commitpoint.Session{ada})
			refused(t, out, err)
			require.Empty(t, u.requests)
		})
	}
}

func TestNew(t *testing.T) {
	src := func(context.Context) (string, error) { return token, nil }
	for name, build := range map[string]func() (*Client, error){
		"plain http":        func() (*Client, error) { return New("http://um/admin/graphql", issuer, src) },
		"relative endpoint": func() (*Client, error) { return New("/admin/graphql", issuer, src) },
		"other scheme":      func() (*Client, error) { return New("ftp://um/admin/graphql", issuer, src) },
		"userinfo":          func() (*Client, error) { return New("https://u:p@um/admin/graphql", issuer, src) },
		"no issuer":         func() (*Client, error) { return New("https://um/admin/graphql", "", src) },
		"no token source":   func() (*Client, error) { return New("https://um/admin/graphql", issuer, nil) },
		"no timeout":        func() (*Client, error) { return New("https://um/admin/graphql", issuer, src, WithTimeout(0)) },
		"a negative timeout": func() (*Client, error) {
			return New("https://um/admin/graphql", issuer, src, WithTimeout(-time.Second))
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := build()
			require.Error(t, err)
			require.Nil(t, c)
		})
	}
	c, err := New("https://um/admin/graphql", issuer, src)
	require.NoError(t, err)
	require.Equal(t, defaultTimeout, c.timeout)
}
