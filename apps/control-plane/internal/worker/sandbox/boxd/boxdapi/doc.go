// Package boxdapi is the gRPC client for the part of boxd's API in boxd.proto.
//
// To change it, edit boxd.proto and run, in this directory, with protoc,
// protoc-gen-go 1.36.12, and protoc-gen-go-grpc 1.6.2 installed:
//
//	go generate .
package boxdapi

//go:generate protoc --go_out=. --go_opt=paths=source_relative --go-grpc_out=. --go-grpc_opt=paths=source_relative boxd.proto
