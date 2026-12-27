package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/meshploy/packages/hostagent"
	"github.com/meshploy/packages/hostagent/dnsprovider"
	"github.com/spf13/cobra"
)

// `meshploy domain connect-dns` connects the base domain to its DNS provider
// while the server is being installed, before there is a console to do it in.
// install.sh runs it twice: --check as the question is answered, and again
// once the whole configuration is confirmed, which is when it writes records.
//
// The token comes on stdin, never as an argument, which every process on the
// machine could read.

// openDNSProvider is replaced in tests.
var openDNSProvider = dnsprovider.New

type dnsConnectOptions struct {
	domain    string
	publicIP  string
	check     bool
	connected bool
}

var dnsConnect dnsConnectOptions

// errNotConnected is the answer of --connected, for the exit status alone.
var errNotConnected = errors.New("this domain has no DNS provider connected")

var domainConnectCmd = &cobra.Command{
	Use:   "connect-dns",
	Short: "Connect the base domain to Cloudflare while installing",
	Long: `Reads a Cloudflare API token on stdin, writes the records that point the base
domain at this server, and leaves the token for the console, which keeps it
under Integrations once the first account is registered.

The installer runs this. On a server that is already set up, connect the
provider in the console instead.`,
	Hidden:        true,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		if os.Getuid() != 0 {
			return errors.New("domain connect-dns requires root - re-run with sudo")
		}
		if dnsConnect.connected {
			id, err := dnsProviderConnected(dnsConnect.domain)
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), id)
			return nil
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 90*time.Second)
		defer cancel()
		return runDomainConnect(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), dnsConnect)
	},
}

// maxDNSToken is far above any provider's token.
const maxDNSToken = 4096

func runDomainConnect(ctx context.Context, in io.Reader, out io.Writer, o dnsConnectOptions) (err error) {
	raw, err := io.ReadAll(io.LimitReader(in, maxDNSToken))
	if err != nil {
		return err
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return errors.New("no token was given")
	}
	// A provider may quote the token it refuses.
	defer func() {
		if err != nil {
			err = errors.New(strings.ReplaceAll(err.Error(), token, "[token]"))
		}
	}()

	client, err := openDNSProvider(dnsprovider.Cloudflare, token)
	if err != nil {
		return err
	}
	zones, err := dnsprovider.Check(ctx, client)
	if err != nil {
		return err
	}
	var editable []dnsprovider.Zone
	var names []string
	for _, z := range zones {
		if z.CanEdit {
			editable = append(editable, z)
			names = append(names, z.Name)
		}
	}
	zone, ok := dnsprovider.ZoneFor(editable, o.domain)
	if !ok {
		return fmt.Errorf("this token cannot edit the zone that holds %s; it can edit %s", o.domain, strings.Join(names, ", "))
	}

	// The IDs of an earlier run are kept, so the records it wrote are still
	// recognised as Meshploy's.
	setup := hostagent.DNSSetup{DomainID: uuid.NewString(), ProviderID: uuid.NewString()}
	if prev, err := hostagent.ReadDNSSetup(hostDir, o.domain); err == nil && prev != nil {
		setup = *prev
	}
	setup.Domain, setup.Kind, setup.Token, setup.Zones = o.domain, string(dnsprovider.Cloudflare), token, names
	comment := hostagent.DNSRecordComment(setup.DomainID)
	if o.check {
		if err := dnsprovider.CanPoint(ctx, client, zone, o.domain, o.publicIP, comment); err != nil {
			return err
		}
		fmt.Fprintf(out, "The token can edit %s.\n", zone.Name)
		return nil
	}

	// Saved before the records are written: records nothing remembers could
	// not be told from the operator's own.
	if err := hostagent.WriteDNSSetup(hostDir, setup); err != nil {
		return err
	}
	if err := dnsprovider.PointDomain(ctx, client, zone, o.domain, o.publicIP, comment); err != nil {
		cleanup := dnsprovider.UnpointDomain(ctx, client, zone, o.domain, comment)
		return errors.Join(err, cleanup, hostagent.RemoveDNSSetup(hostDir))
	}
	fmt.Fprintf(out, "*.%s points at %s.\n", o.domain, o.publicIP)
	return nil
}

// dnsProviderConnected returns the ID of the provider this gateway's edge gets
// the domain's certificates through.
func dnsProviderConnected(domain string) (string, error) {
	snap, err := hostagent.ReadEdgeSnapshot(hostagent.Local(hostDir))
	if err != nil {
		return "", err
	}
	for _, d := range snap.Domains {
		if d.BaseDomain == domain && d.DNSProvider != nil {
			return d.DNSProvider.ID, nil
		}
	}
	return "", errNotConnected
}

// dnsSetupCredentials is the token of the provider the installer was given,
// for an apply that builds its snapshot from .env. Nil when there is none, or
// the domain's DNS is arranged another way.
func dnsSetupCredentials() (hostagent.DNSCredentials, error) {
	if !domainApplyFromEnv || strings.TrimSpace(readEnvVar("DNS_MODE")) != hostagent.EdgeDNSOnDemand {
		return nil, nil
	}
	setup, err := hostagent.ReadDNSSetup(hostDir, strings.TrimSpace(readEnvVar("DOMAIN")))
	if err != nil || setup == nil {
		return nil, err
	}
	return hostagent.DNSCredentials{setup.ProviderID: setup.Token}, nil
}

func init() {
	f := domainConnectCmd.Flags()
	f.StringVar(&dnsConnect.domain, "domain", "", "The base domain")
	f.StringVar(&dnsConnect.publicIP, "public-ip", "", "The address its records point at")
	f.BoolVar(&dnsConnect.check, "check", false, "Check the token and the domain's records, and change nothing")
	f.BoolVar(&dnsConnect.connected, "connected", false, "Print the ID of the DNS provider the domain has connected here, or fail")
	_ = domainConnectCmd.MarkFlagRequired("domain")
	domainCmd.AddCommand(domainConnectCmd)
}
