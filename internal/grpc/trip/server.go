package trip

import (
	"context"

	tripv1 "github.com/MichaelRayven/go-course/internal/generated/trip/v1"
	creategrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/create"
	finishgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/finish"
	getgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/get"
	createposgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/position/create"
	listposgrpc "github.com/MichaelRayven/go-course/internal/grpc/trip/position/list"
)

type Handlers struct {
	Create         *creategrpc.Handler
	Get            *getgrpc.Handler
	Finish         *finishgrpc.Handler
	CreatePosition *createposgrpc.Handler
	ListPositions  *listposgrpc.Handler
}

type Server struct {
	tripv1.UnimplementedTripServiceServer
	handlers Handlers
}

func NewServer(handlers Handlers) *Server {
	return &Server{handlers: handlers}
}

func (s *Server) CreateTrip(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	return s.handlers.Create.Handle(ctx, req)
}

func (s *Server) GetTrip(ctx context.Context, req *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	return s.handlers.Get.Handle(ctx, req)
}

func (s *Server) FinishTrip(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	return s.handlers.Finish.Handle(ctx, req)
}

func (s *Server) AddPosition(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	return s.handlers.CreatePosition.Handle(ctx, req)
}

func (s *Server) ListPositions(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	return s.handlers.ListPositions.Handle(ctx, req)
}
