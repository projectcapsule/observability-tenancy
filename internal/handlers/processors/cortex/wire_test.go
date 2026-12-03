package cortex

import (
	"github.com/golang/snappy"
	"github.com/prometheus/prometheus/prompb"
)

func marshal(req *prompb.WriteRequest) ([]byte, error) {
	b, err := req.Marshal()
	if err != nil {
		return nil, err
	}
	return snappy.Encode(nil, b), nil
}
func unmarshal(body []byte) (*prompb.WriteRequest, error) {
	b, err := snappy.Decode(nil, body)
	if err != nil {
		return nil, err
	}
	req := &prompb.WriteRequest{}
	if err := req.Unmarshal(b); err != nil {
		return nil, err
	}
	return req, nil
}
