package client_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/meshploy/packages/client"
)

// A provisioning token is minted where the server serves it, with the role
// the machine joins as when one is named.
func TestCreateProvisioningToken(t *testing.T) {
	var got []map[string]string
	srv := newServer(t, []routeHandler{{http.MethodPost, "/api/v1/orgs/" + testOrg + "/node-provisioning-tokens", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		writeJSON(w, client.ProvisioningToken{ID: "t1", Label: body["label"], Token: "mprov-x"})
	}}})
	defer srv.Close()
	c := client.New(srv.URL, "tok")

	if tok, err := c.CreateProvisioningToken(testOrg, "box"); err != nil || tok.Token != "mprov-x" {
		t.Fatalf("default role: %v %+v", err, tok)
	}
	if _, err := c.CreateProvisioningTokenFor(testOrg, "laptop", "mesh"); err != nil {
		t.Fatal(err)
	}
	if _, set := got[0]["mesh_role"]; set || got[1]["mesh_role"] != "mesh" {
		t.Errorf("bodies sent: %+v", got)
	}
}
