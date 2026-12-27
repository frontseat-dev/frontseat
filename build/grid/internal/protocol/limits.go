// Package protocol holds limits shared by the embedded storage service and its client.
package protocol

// MessageLimit bounds an individual storage RPC message in bytes.
const MessageLimit = 4 << 20
