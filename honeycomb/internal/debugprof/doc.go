// Package debugprof serves the Go runtime profiles of one process on demand
// over a private unix domain socket.
//
// The profiler is off unless someone asks for it. Nothing in this package
// listens until Start is called with a socket path, the listener is always a
// unix domain socket and never TCP, and the socket file is created 0600 inside
// a directory no other user reaches. A daemon that runs without the flag never
// creates the file at all, so a machine that never asks for a profile carries
// no extra listener, no extra goroutine and no extra file.
//
// The endpoints are the net/http/pprof handlers registered on a private
// http.ServeMux, so the profiling surface is exactly the pprof paths and never
// the DefaultServeMux of the process. Importing net/http/pprof installs its
// handlers on DefaultServeMux as a side effect of its own init function; this
// package never serves DefaultServeMux, so nothing is reachable through it.
//
// Only the local operator can connect: the socket file is 0600 and its
// directory is 0700, so a second user of the same computer cannot read a
// profile of this process, let alone ask it for one.
package debugprof
