// Package httpapi exposes the service over HTTP/JSON (gorilla/mux). Bodies
// are the protojson encoding of the memory.v1 messages.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gorilla/mux"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/greenthread-ai/memorydb/internal/auth"
	"github.com/greenthread-ai/memorydb/internal/service"
	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
)

// Options bounds request handling.
type Options struct {
	MaxBodyBytes   int64
	RequestTimeout time.Duration
	// MCP, if set, is served at /mcp and /mcp/{agent} (Model Context Protocol,
	// streamable HTTP). Built by internal/mcpapi on the same service.
	MCP http.Handler
	// Auth, if set, requires "Authorization: Bearer <token>" on /v1 and /mcp
	// (not /healthz or /readyz) and puts the identity in the request context.
	Auth *auth.Store
}

type api struct {
	s    *service.Service
	opts Options
}

var marshal = protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}

// New returns the HTTP handler.
func New(s *service.Service, o Options) http.Handler {
	if o.MaxBodyBytes <= 0 {
		o.MaxBodyBytes = 8 << 20
	}
	if o.RequestTimeout <= 0 {
		o.RequestTimeout = 30 * time.Second
	}
	a := &api{s: s, opts: o}
	r := mux.NewRouter()
	r.HandleFunc("/healthz", a.healthz).Methods(http.MethodGet)
	r.HandleFunc("/readyz", a.readyz).Methods(http.MethodGet)
	v1 := r.PathPrefix("/v1").Subrouter()
	v1.Use(a.authenticate)
	v1.Use(a.timeout)
	v1.HandleFunc("/events", a.appendEvents).Methods(http.MethodPost)
	v1.HandleFunc("/events/{id}", a.deleteEvent).Methods(http.MethodDelete)
	v1.HandleFunc("/search", a.search).Methods(http.MethodPost)
	v1.HandleFunc("/stats", a.stats).Methods(http.MethodGet)
	if o.MCP != nil {
		r.PathPrefix("/mcp").Handler(a.authenticate(http.TimeoutHandler(o.MCP, o.RequestTimeout,
			`{"error":{"code":"DEADLINE_EXCEEDED","message":"request timeout"}}`)))
	}
	r.NotFoundHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeErr(w, &service.Error{Kind: service.KindNotFound, Msg: "no such route"})
	})
	r.MethodNotAllowedHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = io.WriteString(w, `{"error":{"code":"METHOD_NOT_ALLOWED","message":"method not allowed"}}`)
	})
	return r
}

// authenticate enforces bearer tokens when auth is configured.
func (a *api) authenticate(next http.Handler) http.Handler {
	if a.opts.Auth == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := a.opts.Auth.Authenticate(auth.BearerToken(r.Header.Get("Authorization")))
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="memoryd"`)
			writeErr(w, &service.Error{Kind: service.KindUnauthenticated, Msg: err.Error()})
			return
		}
		next.ServeHTTP(w, r.WithContext(auth.WithIdentity(r.Context(), id)))
	})
}

func (a *api) timeout(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), a.opts.RequestTimeout)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (a *api) decode(w http.ResponseWriter, r *http.Request, m proto.Message) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, a.opts.MaxBodyBytes))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return &service.Error{Kind: service.KindResource, Msg: "request body exceeds MEMORY_MAX_BODY_BYTES"}
		}
		return &service.Error{Kind: service.KindInvalid, Msg: "could not read request body"}
	}
	if err := protojson.Unmarshal(body, m); err != nil {
		return &service.Error{Kind: service.KindInvalid, Msg: "invalid JSON request body"}
	}
	return nil
}

func write(w http.ResponseWriter, code int, m proto.Message) {
	b, err := marshal.Marshal(m)
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(append(b, '\n'))
}

func writeErr(w http.ResponseWriter, err error) {
	err = service.Classify(err)
	k := service.KindOf(err)
	var se *service.Error
	msg := "internal error"
	if errors.As(err, &se) {
		msg = se.Msg
	}
	b, _ := marshalErr(k.String(), msg)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(k.HTTPStatus())
	_, _ = w.Write(b)
}

func marshalErr(code, msg string) ([]byte, error) {
	// Small fixed shape: {"error":{"code":..,"message":..}}
	type e struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	return jsonMarshal(map[string]e{"error": {Code: code, Message: msg}})
}

func requestID(r *http.Request, fromBody string) string {
	if fromBody != "" {
		return fromBody
	}
	return r.Header.Get("X-Request-Id")
}

func (a *api) appendEvents(w http.ResponseWriter, r *http.Request) {
	req := &pb.AppendRequest{}
	if err := a.decode(w, r, req); err != nil {
		writeErr(w, err)
		return
	}
	req.RequestId = requestID(r, req.GetRequestId())
	resp, err := a.s.Append(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	write(w, http.StatusOK, resp)
}

func (a *api) search(w http.ResponseWriter, r *http.Request) {
	req := &pb.SearchRequest{}
	if err := a.decode(w, r, req); err != nil {
		writeErr(w, err)
		return
	}
	req.RequestId = requestID(r, req.GetRequestId())
	resp, err := a.s.Search(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	write(w, http.StatusOK, resp)
}

func (a *api) deleteEvent(w http.ResponseWriter, r *http.Request) {
	req := &pb.DeleteEventRequest{
		RequestId: requestID(r, ""),
		Namespace: r.URL.Query().Get("namespace"),
		EventId:   mux.Vars(r)["id"],
	}
	resp, err := a.s.DeleteEvent(r.Context(), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	write(w, http.StatusOK, resp)
}

func (a *api) stats(w http.ResponseWriter, r *http.Request) {
	resp, err := a.s.Stats(r.Context(), &pb.StatsRequest{})
	if err != nil {
		writeErr(w, err)
		return
	}
	write(w, http.StatusOK, resp)
}

func (a *api) healthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"status":"ok"}`+"\n")
}

func (a *api) readyz(w http.ResponseWriter, r *http.Request) {
	if err := a.s.Ready(r.Context()); err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"status":"ready"}`+"\n")
}

func jsonMarshal(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
