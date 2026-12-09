// Panic recovery: a panic in any worker or agent gRPC handler, or in an
// interceptor below the recovery one, ends that one call with Internal
// instead of stopping the manager (backlog 2.167). net/http recovers its
// handlers' panics itself; grpc-go does not.
package grpcsrv

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// recoverUnaryInterceptor answers a panicking unary call with Internal.
// It is installed first in the chain, so it also covers the auth
// interceptor's own code (newGRPCServer).
func (s *Server) recoverUnaryInterceptor(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	defer func() {
		if r := recover(); r != nil {
			resp, err = nil, s.recovered(info.FullMethod, r)
		}
	}()
	return handler(ctx, req)
}

// recoverStreamInterceptor is recoverUnaryInterceptor for streams. The
// panic ends only the stream whose goroutine raised it.
func (s *Server) recoverStreamInterceptor(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = s.recovered(info.FullMethod, r)
		}
	}()
	return handler(srv, ss)
}

// recovered logs the panic with its stack and returns the generic answer.
// The panic value is logged only when it is a runtime error (a nil map, an
// index out of range): anything else may carry a request's data or a
// secret, so only its type is recorded. The request itself is never
// logged. The caller learns nothing beyond "internal error".
func (s *Server) recovered(method string, r any) error {
	detail := fmt.Sprintf("%T", r)
	var re runtime.Error
	if err, ok := r.(error); ok && errors.As(err, &re) {
		detail = re.Error()
	}
	s.log().Error("grpc handler panic recovered", "method", method, "panic", detail, "stack", string(debug.Stack()))
	return status.Error(codes.Internal, "internal error")
}

// runEventsMethod names RunEvents' own goroutines in the panic log.
const runEventsMethod = "/pulsix.worker.v1.WorkerService/RunEvents"

// guard runs fn and turns its panic into the recovered Internal error. It
// is for goroutines a handler starts itself: those run outside the
// interceptor chain, so no interceptor can recover them.
func (s *Server) guard(method string, fn func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = s.recovered(method, r)
		}
	}()
	return fn()
}
