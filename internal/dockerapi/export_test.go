package dockerapi

import "github.com/moby/moby/client"

// RawClient exposes the wrapped client to tests, which use it to prove that
// mutating calls are blocked by Guard before anything is sent.
func RawClient(c *Client) *client.Client { return c.cli }

// ContextHost exposes contextHost to tests.
var ContextHost = contextHost
