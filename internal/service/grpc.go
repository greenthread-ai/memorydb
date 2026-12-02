package service

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/greenthread-ai/memorydb/internal/auth"

	pb "github.com/greenthread-ai/memorydb/proto/memory/v1"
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

// AuthInterceptor requires a bearer token in the "authorization" metadata and
// puts the identity in the context (gRPC health checks are exempt).
func AuthInterceptor(store *auth.Store) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		if store == nil || info.FullMethod == "/grpc.health.v1.Health/Check" {
			return h(ctx, req)
		}
		token := ""
		if md, ok := metadata.FromIncomingContext(ctx); ok {
			if v := md.Get("authorization"); len(v) > 0 {
				token = auth.BearerToken(v[0])
			}
		}
		id, err := store.Authenticate(token)
		if err != nil {
			return nil, &Error{Kind: KindUnauthenticated, Msg: err.Error()}
		}
		return h(auth.WithIdentity(ctx, id), req)
	}
}
