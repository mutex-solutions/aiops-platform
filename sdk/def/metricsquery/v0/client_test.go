// SPDX-License-Identifier: Apache-2.0

package metricsquery_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	metricsquery "github.com/mutex-solutions/aiops-platform/sdk/def/metricsquery/v0"
	tenantsfake "github.com/mutex-solutions/aiops-platform/sdk/def/tenants/v0/fake"
)

// answer returns what Client makes of a data object, and the call it sent.
func answer(t *testing.T, data string, at time.Time) (*metricsquery.Result, metricsquery.Call, error) {
	var sent metricsquery.Call
	q := metricsquery.Client(func(_ context.Context, c metricsquery.Call) (int, []byte, error) {
		sent = c
		return 200, []byte(`{"status":"success","data":` + data + `}`), nil
	})
	res, err := q.Instant(tenantsfake.As(t.Context(), "acme"), "h", at)
	return res, sent, err
}

// A sample of a native histogram is no value of zero, and it stands among the other samples
// of its series in the order of time.
func TestNativeHistograms(t *testing.T) {
	res, sent, err := answer(t, `{"resultType":"matrix","result":[{"metric":{"__name__":"h"},"values":[[3.5,"7"]],
		"histograms":[[1.25,{"count":"3","sum":"4.5","buckets":[[0,"1","2","2"],[3,"-0.5","0.5","1"]]}]]}]}`, time.UnixMilli(1766400000123))
	if err != nil {
		t.Fatal(err)
	}
	want := []metricsquery.Point{
		{At: time.UnixMilli(1250).UTC(), Histogram: &metricsquery.Histogram{Count: 3, Sum: 4.5, Buckets: []metricsquery.Bucket{
			{Lower: 1, Upper: 2, IncludesUpper: true, Count: 2}, {Lower: -0.5, Upper: 0.5, IncludesLower: true, IncludesUpper: true, Count: 1}}}},
		{At: time.UnixMilli(3500).UTC(), Value: 7},
	}
	if got := res.Series[0].Points; !reflect.DeepEqual(got, want) {
		t.Errorf("points = %+v, want %+v", got, want)
	}
	if got := sent.Params.Get("time"); got != "1766400000.123" {
		t.Errorf("the time was sent as %s", got)
	}
}

// A body that does not have the form of its type is an error and never a result with less in
// it.
func TestMalformedAnswers(t *testing.T) {
	for _, data := range []string{
		`{"resultType":"vector","result":[{"metric":{}}]}`,
		`{"resultType":"vector","result":[{"metric":{},"value":[1]}]}`,
		`{"resultType":"vector","result":[{"metric":{},"value":[1,"x"]}]}`,
		`{"resultType":"vector","result":[{"metric":{},"value":["1","2"]}]}`,
		`{"resultType":"vector","result":{}}`,
		`{"resultType":"scalar","result":[1]}`,
		`{"resultType":"string","result":[1,2]}`,
		`{"resultType":"matrix","result":[{"metric":{},"histograms":[[1,{"count":"1","sum":"1","buckets":[[0,"1","2"]]}]]}]}`,
		`{"resultType":"matrix","result":[{"metric":{},"histograms":[[1,{"count":"1"}]]}]}`,
		`[]`,
	} {
		if res, _, err := answer(t, data, time.Unix(1, 0)); res != nil || !errors.Is(err, metricsquery.ErrAnswer) {
			t.Errorf("%s: %+v, %v; want ErrAnswer", data, res, err)
		}
	}
}
