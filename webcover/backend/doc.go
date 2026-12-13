// Package backend runs a covered Go HTTP handler under webcover.
// Build the server with -cover -covermode=atomic. When using -coverpkg,
// include both main and the handler packages. Reserve stdin and stdout
// for the collector and send application logs to stderr.
//
//	func main() {
//		if err := backend.Serve(app.Handler()); err != nil {
//			log.Fatal(err)
//		}
//	}
package backend
