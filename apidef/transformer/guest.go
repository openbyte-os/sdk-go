package transformer

import (
	"encoding/json"
	"errors"
	"io"
	"os"
)

// Read returns the call this run of the transformer serves.
func Read() (*Input, error) {
	in := &Input{}
	return in, json.NewDecoder(io.LimitReader(os.Stdin, 8<<20)).Decode(in)
}

// Write returns the transformer's answer to the platform.
func Write(out *Output) error { return json.NewEncoder(os.Stdout).Encode(out) }

// JSON is a response with a JSON body.
func JSON(status int, body any) (*Output, error) {
	raw, err := json.Marshal(body)
	return &Output{Status: status, Body: raw}, err
}

// Do makes one call to the app and returns its reply. A reply with a failure
// status is returned without an error.
func Do(call *Call) (*Reply, error) {
	raw, err := json.Marshal(call)
	if err != nil {
		return nil, err
	}
	answer := exchange(raw)
	if answer == nil {
		return nil, errors.New("the platform refused the call")
	}
	reply := &Reply{}
	if err := json.Unmarshal(answer, reply); err != nil {
		return nil, err
	}
	if reply.Error != "" {
		return nil, errors.New(reply.Error)
	}
	return reply, nil
}
