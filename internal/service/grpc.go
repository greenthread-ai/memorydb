package service

import (
	"context"

	pb "github.com/nickglynn/memorydb/proto/memory/v1"
)

// GRPC adapts Service to the generated gRPC interface. *Error implements
// GRPCStatus, so codes map through the same table as HTTP.
type GRPC struct {
	pb.UnimplementedMemoryServiceServer
	S *Service
}

func (g *GRPC) Append(ctx context.Context, r *pb.AppendRequest) (*pb.AppendResponse, error) {
	return g.S.Append(ctx, r)
}

func (g *GRPC) Search(ctx context.Context, r *pb.SearchRequest) (*pb.SearchResponse, error) {
	return g.S.Search(ctx, r)
}

func (g *GRPC) DeleteEvent(ctx context.Context, r *pb.DeleteEventRequest) (*pb.DeleteEventResponse, error) {
	return g.S.DeleteEvent(ctx, r)
}

func (g *GRPC) Stats(ctx context.Context, r *pb.StatsRequest) (*pb.StatsResponse, error) {
	return g.S.Stats(ctx, r)
}

func (g *GRPC) Backup(ctx context.Context, r *pb.BackupRequest) (*pb.BackupResponse, error) {
	return g.S.Backup(ctx, r)
}
