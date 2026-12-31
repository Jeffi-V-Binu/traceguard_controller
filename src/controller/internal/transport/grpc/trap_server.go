package grpc

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/traceguard/controller/internal/domain"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/encoding"
	"google.golang.org/grpc/status"
)

const (
	// ServiceName is the fully-qualified gRPC service name matching api/proto/trap.proto.
	ServiceName = "traceguard.trap.v1.TrapService"
	// CodecName is the content subtype used by TrapService when protoc-generated
	// proto.Message types are not compiled in this environment.
	CodecName = "traceguard-json"

	evaluateTrapFullMethod   = "/" + ServiceName + "/EvaluateTrap"
	registerBlocksFullMethod = "/" + ServiceName + "/RegisterBlocks"
)

type jsonCodec struct{}

func (jsonCodec) Marshal(v any) ([]byte, error)   { return json.Marshal(v) }
func (jsonCodec) Unmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
func (jsonCodec) Name() string                    { return CodecName }

func init() {
	encoding.RegisterCodec(jsonCodec{})
}

// EvaluateTrapRequest mirrors trap.proto EvaluateTrapRequest.
type EvaluateTrapRequest struct {
	BlockID      string            `json:"block_id"`
	ServiceName  string            `json:"service_name,omitempty"`
	FilePath     string            `json:"file_path,omitempty"`
	LineNumber   int32             `json:"line_number,omitempty"`
	FunctionName string            `json:"function_name,omitempty"`
	TraceID      string            `json:"trace_id,omitempty"`
	SpanID       string            `json:"span_id,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// FaultSpec mirrors trap.proto FaultSpec.
type FaultSpec struct {
	FaultType    string `json:"fault_type"`
	ErrorMessage string `json:"error_message,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	DelayMS      int32  `json:"delay_ms,omitempty"`
}

// EvaluateTrapResponse mirrors trap.proto EvaluateTrapResponse.
type EvaluateTrapResponse struct {
	Inject      bool       `json:"inject"`
	InjectionID string     `json:"injection_id,omitempty"`
	Fault       *FaultSpec `json:"fault,omitempty"`
	Reason      string     `json:"reason"`
}

// RegisterBlockItem mirrors trap.proto RegisterBlockItem.
type RegisterBlockItem struct {
	BlockID      string `json:"block_id"`
	FilePath     string `json:"file_path,omitempty"`
	LineNumber   int32  `json:"line_number,omitempty"`
	FunctionName string `json:"function_name,omitempty"`
}

// RegisterBlocksRequest mirrors trap.proto RegisterBlocksRequest.
type RegisterBlocksRequest struct {
	ServiceName string              `json:"service_name"`
	Blocks      []RegisterBlockItem `json:"blocks"`
}

// RegisterBlocksResponse mirrors trap.proto RegisterBlocksResponse.
type RegisterBlocksResponse struct {
	Registered int32 `json:"registered"`
}

// TrapServiceServer is the server API for TrapService.
type TrapServiceServer interface {
	EvaluateTrap(context.Context, *EvaluateTrapRequest) (*EvaluateTrapResponse, error)
	RegisterBlocks(context.Context, *RegisterBlocksRequest) (*RegisterBlocksResponse, error)
}

// TrapServiceClient is the client API for TrapService.
type TrapServiceClient interface {
	EvaluateTrap(ctx context.Context, in *EvaluateTrapRequest, opts ...grpc.CallOption) (*EvaluateTrapResponse, error)
	RegisterBlocks(ctx context.Context, in *RegisterBlocksRequest, opts ...grpc.CallOption) (*RegisterBlocksResponse, error)
}

type trapServiceClient struct {
	cc grpc.ClientConnInterface
}

// NewTrapServiceClient creates a gRPC client for TrapService.
func NewTrapServiceClient(cc grpc.ClientConnInterface) TrapServiceClient {
	return &trapServiceClient{cc: cc}
}

func (c *trapServiceClient) EvaluateTrap(ctx context.Context, in *EvaluateTrapRequest, opts ...grpc.CallOption) (*EvaluateTrapResponse, error) {
	out := new(EvaluateTrapResponse)
	callOpts := append([]grpc.CallOption{grpc.CallContentSubtype(CodecName)}, opts...)
	if err := c.cc.Invoke(ctx, evaluateTrapFullMethod, in, out, callOpts...); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *trapServiceClient) RegisterBlocks(ctx context.Context, in *RegisterBlocksRequest, opts ...grpc.CallOption) (*RegisterBlocksResponse, error) {
	out := new(RegisterBlocksResponse)
	callOpts := append([]grpc.CallOption{grpc.CallContentSubtype(CodecName)}, opts...)
	if err := c.cc.Invoke(ctx, registerBlocksFullMethod, in, out, callOpts...); err != nil {
		return nil, err
	}
	return out, nil
}

// TrapService_ServiceDesc is the grpc.ServiceDesc for TrapService.
var TrapService_ServiceDesc = grpc.ServiceDesc{
	ServiceName: ServiceName,
	HandlerType: (*TrapServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{
			MethodName: "EvaluateTrap",
			Handler:    evaluateTrapHandler,
		},
		{
			MethodName: "RegisterBlocks",
			Handler:    registerBlocksHandler,
		},
	},
	Streams:  []grpc.StreamDesc{},
	Metadata: "api/proto/trap.proto",
}

func evaluateTrapHandler(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	in := new(EvaluateTrapRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(TrapServiceServer).EvaluateTrap(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: evaluateTrapFullMethod,
	}
	handler := func(ctx context.Context, req any) (any, error) {
		return srv.(TrapServiceServer).EvaluateTrap(ctx, req.(*EvaluateTrapRequest))
	}
	return interceptor(ctx, in, info, handler)
}

func registerBlocksHandler(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
	in := new(RegisterBlocksRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	if interceptor == nil {
		return srv.(TrapServiceServer).RegisterBlocks(ctx, in)
	}
	info := &grpc.UnaryServerInfo{
		Server:     srv,
		FullMethod: registerBlocksFullMethod,
	}
	handler := func(ctx context.Context, req any) (any, error) {
		return srv.(TrapServiceServer).RegisterBlocks(ctx, req.(*RegisterBlocksRequest))
	}
	return interceptor(ctx, in, info, handler)
}

// RegisterTrapServiceServer registers TrapService on a gRPC server.
func RegisterTrapServiceServer(s grpc.ServiceRegistrar, srv TrapServiceServer) {
	s.RegisterService(&TrapService_ServiceDesc, srv)
}

// TrapServer implements TrapServiceServer and wraps a *grpc.Server lifecycle.
type TrapServer struct {
	decider  domain.ChaosDecider
	registry domain.TrapRegistry
	logger   *slog.Logger
	server   *grpc.Server
}

// NewTrapServer creates a new TrapServer backed directly by domain.ChaosDecider
// and domain.TrapRegistry with zero duplicated business logic.
func NewTrapServer(decider domain.ChaosDecider, registry domain.TrapRegistry, logger *slog.Logger) *TrapServer {
	if logger == nil {
		logger = slog.Default()
	}
	s := &TrapServer{
		decider:  decider,
		registry: registry,
		logger:   logger,
		server:   grpc.NewServer(),
	}
	RegisterTrapServiceServer(s.server, s)
	return s
}

// Serve begins accepting gRPC connections on ln.
func (s *TrapServer) Serve(ln net.Listener) error {
	return s.server.Serve(ln)
}

// GracefulStop gracefully stops the underlying gRPC server.
func (s *TrapServer) GracefulStop() {
	s.server.GracefulStop()
}

// Stop immediately stops the underlying gRPC server.
func (s *TrapServer) Stop() {
	s.server.Stop()
}

// EvaluateTrap delegates directly to domain.ChaosDecider with HTTP Trap API parity.
func (s *TrapServer) EvaluateTrap(ctx context.Context, req *EvaluateTrapRequest) (*EvaluateTrapResponse, error) {
	if req == nil || strings.TrimSpace(req.BlockID) == "" {
		return nil, status.Error(codes.InvalidArgument, "block_id is required")
	}

	serviceName := strings.TrimSpace(req.ServiceName)
	if serviceName == "" {
		serviceName = "unknown-service"
	}

	trap := domain.TrapContext{
		BlockID:      strings.TrimSpace(req.BlockID),
		ServiceName:  serviceName,
		FilePath:     req.FilePath,
		LineNumber:   int(req.LineNumber),
		FunctionName: req.FunctionName,
		TraceID:      req.TraceID,
		SpanID:       req.SpanID,
		Metadata:     req.Metadata,
		Timestamp:    time.Now().UTC(),
	}

	decision, err := s.decider.EvaluateTrap(ctx, trap)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidInput) {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		s.logger.Error("grpc trap evaluation failed, failing open",
			"block_id", trap.BlockID,
			"service_name", trap.ServiceName,
			"error", err,
		)
		return &EvaluateTrapResponse{
			Inject: false,
			Reason: "internal_error",
		}, nil
	}

	resp := &EvaluateTrapResponse{
		Inject:      decision.Inject,
		InjectionID: decision.InjectionID,
		Reason:      decision.Reason,
	}
	if decision.Fault != nil {
		resp.Fault = &FaultSpec{
			FaultType:    decision.Fault.FaultType,
			ErrorMessage: decision.Fault.ErrorMessage,
			ErrorCode:    decision.Fault.ErrorCode,
			DelayMS:      int32(decision.Fault.DelayMs),
		}
	}
	return resp, nil
}

// RegisterBlocks delegates directly to domain.TrapRegistry with HTTP Trap API parity.
func (s *TrapServer) RegisterBlocks(ctx context.Context, req *RegisterBlocksRequest) (*RegisterBlocksResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}

	serviceName := strings.TrimSpace(req.ServiceName)
	if serviceName == "" {
		serviceName = "unknown-service"
	}

	var registered int32
	for _, item := range req.Blocks {
		if strings.TrimSpace(item.BlockID) == "" {
			continue
		}
		block := domain.RegisteredBlock{
			BlockID:      strings.TrimSpace(item.BlockID),
			ServiceName:  serviceName,
			FilePath:     item.FilePath,
			LineNumber:   int(item.LineNumber),
			FunctionName: item.FunctionName,
		}
		if err := s.registry.RegisterBlock(ctx, block); err != nil {
			if errors.Is(err, domain.ErrInvalidInput) {
				return nil, status.Error(codes.InvalidArgument, err.Error())
			}
			s.logger.Error("grpc failed to register block",
				"block_id", item.BlockID,
				"service_name", serviceName,
				"error", err,
			)
			return nil, status.Error(codes.Internal, "failed to register blocks")
		}
		registered++
	}

	return &RegisterBlocksResponse{Registered: registered}, nil
}
