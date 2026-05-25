package proto_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MUlt1mate/protoc-gen-httpgo/example/proto/common"
	httpproto "github.com/MUlt1mate/protoc-gen-httpgo/example/proto/nethttp"
)

// typedHandler is a minimal ServiceNameHTTPGoService implementation that only
// covers the methods exercised by the typed-middleware tests. The rest panic
// to make accidental coverage gaps loud.
type typedHandler struct {
	httpproto.ServiceNameHTTPGoService
	rpc func(ctx context.Context, req *common.InputMsgName) (*common.OutputMsgName, error)
}

func (h *typedHandler) RPCName(ctx context.Context, req *common.InputMsgName) (*common.OutputMsgName, error) {
	return h.rpc(ctx, req)
}

func TestTypedMiddleware_HappyPath(t *testing.T) {
	var (
		httpCalls    atomic.Int32
		svcCalls     atomic.Int32
		seenInfo     httpproto.HTTPGoServiceInfo
		replacedArg  atomic.Bool
	)

	handler := &typedHandler{
		rpc: func(_ context.Context, req *common.InputMsgName) (*common.OutputMsgName, error) {
			if req.StringArgument != "rewritten-by-middleware" {
				t.Errorf("service middleware did not rewrite req: got %q", req.StringArgument)
			}
			return &common.OutputMsgName{StringValue: req.StringArgument, IntValue: req.Int64Argument}, nil
		},
	}

	mux := http.NewServeMux()
	if err := httpproto.RegisterServiceNameHTTPGoServerWithOptions(
		context.Background(), mux, handler,
		httpproto.HTTPGoServerOptions{
			HTTPMiddlewares: []httpproto.HTTPGoHTTPMiddleware{
				func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						httpCalls.Add(1)
						next.ServeHTTP(w, r)
					})
				},
			},
			ServiceMiddlewares: []httpproto.HTTPGoServiceMiddleware{
				func(ctx context.Context, info httpproto.HTTPGoServiceInfo, req any, next httpproto.HTTPGoServiceHandler) (any, error) {
					svcCalls.Add(1)
					seenInfo = info
					if in, ok := req.(*common.InputMsgName); ok {
						in.StringArgument = "rewritten-by-middleware"
						replacedArg.Store(true)
					}
					return next(ctx, info, req)
				},
			},
		},
	); err != nil {
		t.Fatalf("register: %v", err)
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/RPCName/orig/42", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: %d body=%s", resp.StatusCode, string(body))
	}
	if got := httpCalls.Load(); got != 1 {
		t.Errorf("http middleware calls: want 1, got %d", got)
	}
	if got := svcCalls.Load(); got != 1 {
		t.Errorf("service middleware calls: want 1, got %d", got)
	}
	if !replacedArg.Load() {
		t.Errorf("service middleware did not see *common.InputMsgName")
	}
	if seenInfo.Service != "ServiceName" || seenInfo.Method != "RPCName" {
		t.Errorf("svcInfo: %+v", seenInfo)
	}
	if seenInfo.HTTPMethod != "POST" || seenInfo.Pattern != "/v1/RPCName/{stringArgument}/{int64Argument}" {
		t.Errorf("svcInfo http/pattern: %+v", seenInfo)
	}
	if !strings.Contains(string(body), "rewritten-by-middleware") {
		t.Errorf("response should reflect rewritten request, got: %s", string(body))
	}
}

func TestTypedMiddleware_ErrorEncoder(t *testing.T) {
	wantErr := errors.New("boom from handler")

	handler := &typedHandler{
		rpc: func(_ context.Context, _ *common.InputMsgName) (*common.OutputMsgName, error) {
			return nil, httpproto.HTTPGoStatusError{Code: http.StatusTeapot, Err: wantErr}
		},
	}

	var seenErr error
	mux := http.NewServeMux()
	if err := httpproto.RegisterServiceNameHTTPGoServerWithOptions(
		context.Background(), mux, handler,
		httpproto.HTTPGoServerOptions{
			ErrorEncoder: func(_ context.Context, w http.ResponseWriter, _ *http.Request, err error) {
				seenErr = err
				w.WriteHeader(http.StatusTeapot)
				_, _ = io.WriteString(w, "custom-encoded: "+err.Error())
			},
		},
	); err != nil {
		t.Fatalf("register: %v", err)
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/RPCName/x/1", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusTeapot {
		t.Fatalf("status: %d, body=%s", resp.StatusCode, string(body))
	}
	if !errors.Is(seenErr, wantErr) {
		t.Errorf("ErrorEncoder didn't receive wrapped err: %v", seenErr)
	}
	if !strings.Contains(string(body), "custom-encoded") {
		t.Errorf("custom error body missing: %s", string(body))
	}
}

func TestTypedMiddleware_DefaultErrorEncoder(t *testing.T) {
	handler := &typedHandler{
		rpc: func(_ context.Context, _ *common.InputMsgName) (*common.OutputMsgName, error) {
			return nil, httpproto.HTTPGoStatusError{Code: http.StatusUnauthorized, Err: errors.New("missing token")}
		},
	}

	mux := http.NewServeMux()
	if err := httpproto.RegisterServiceNameHTTPGoServerWithOptions(
		context.Background(), mux, handler, httpproto.HTTPGoServerOptions{},
	); err != nil {
		t.Fatalf("register: %v", err)
	}

	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/v1/RPCName/x/1", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status: %d, body=%s", resp.StatusCode, string(body))
	}
	if !strings.Contains(string(body), "missing token") {
		t.Errorf("default error encoder body should include err.Error(): %s", string(body))
	}
}
