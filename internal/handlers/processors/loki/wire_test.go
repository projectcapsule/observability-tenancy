package loki

import (
	"github.com/golang/snappy"
	"github.com/grafana/loki/pkg/push"
)

func marshal(req *push.PushRequest) ([]byte, error) {
	b, err := req.Marshal()
	if err != nil {
		return nil, err
	}
	return snappy.Encode(nil, b), nil
}
func unmarshal(body []byte) (*push.PushRequest, error) {
	b, err := snappy.Decode(nil, body)
	if err != nil {
		return nil, err
	}
	req := &push.PushRequest{}
	if err := req.Unmarshal(b); err != nil {
		return nil, err
	}
	return req, nil
}
