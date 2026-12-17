// Command front: the zcs-ng webmail.
//
//	front -demo                              fictitious account, to work on the UI without Zimbra
//	front -zimbra https://mail.exemple.fr    accounts of the Zimbra server, password sign-in
//	front -zimbra http://127.0.0.1:8080      mailboxd on the same machine (http locally only)
//
// The front expects to be served under -prefixe (/ng by default) behind the Zimbra proxy, over
// HTTPS: cookies are marked Secure only if the request arrived over HTTPS (directly or with
// X-Forwarded-Proto: https).
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/fluid-ng/modules/front/internal/demo"
	"github.com/fluid-ng/modules/front/internal/mail"
	"github.com/fluid-ng/modules/front/internal/office"
	"github.com/fluid-ng/modules/front/internal/web"
	"github.com/fluid-ng/modules/front/internal/zimbra"
)

func main() {
	listening := flag.String("ecoute", "127.0.0.1:7090", "adresse d'écoute")
	prefix := flag.String("prefixe", "/ng", "chemin sous lequel le front est servi")
	modeDemo := flag.Bool("demo", false, "compte fictif en mémoire, sans serveur Zimbra")
	serverZimbra := flag.String("zimbra", "", "adresse du serveur Zimbra (https://…, ou http:// en local)")
	zimbraCA := flag.String("zimbra-ca", "", "fichier PEM de l'autorité qui a signé le certificat de Zimbra, en plus de celles du système")
	proxies := flag.String("proxy", "", "proxys de confiance, séparés par des virgules (10.0.0.1, 10.0.0.0/8) ; obligatoire derrière un proxy, sinon tous les clients comptent pour une seule adresse")
	officeURL := flag.String("office", "", "adresse de Document Server pour les navigateurs ; sans elle, l'édition passe par l'extension de Zimbra")
	officeFront := flag.String("office-front", "", "adresse du front pour Document Server, préfixe compris (https://…/ng)")
	officeSecret := flag.String("office-secret", "", "fichier qui contient le secret JWT de Document Server")
	officeKey := flag.String("office-cle", "", "fichier qui contient la clé de scellement, que Document Server ne doit pas connaître")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	var store mail.Store
	switch {
	case *modeDemo && *serverZimbra != "":
		log.Error("-demo et -zimbra s'excluent")
		os.Exit(2)
	case *modeDemo:
		store = demo.New(time.Now())
	case *serverZimbra != "":
		if err := verifyZimbra(*serverZimbra); err != nil {
			log.Error("-zimbra", "err", err)
			os.Exit(2)
		}
		client := zimbra.NewClient(*serverZimbra)
		if *zimbraCA != "" {
			if err := client.TrustCA(*zimbraCA); err != nil {
				log.Error("-zimbra-ca", "err", err)
				os.Exit(2)
			}
		}
		store = zimbra.New(client)
	default:
		log.Error("aucune source : -zimbra https://mail.exemple.fr, ou -demo")
		os.Exit(2)
	}

	srv, err := web.New(store, *prefix, log)
	if err != nil {
		log.Error("gabarits", "err", err)
		os.Exit(1)
	}
	if err := srv.TrustProxies(*proxies); err != nil {
		log.Error("-proxy", "err", err)
		os.Exit(2)
	}
	if *officeURL != "" {
		o, err := openOffice(*officeURL, *officeFront, *officeSecret, *officeKey)
		if err != nil {
			log.Error("-office", "err", err)
			os.Exit(2)
		}
		srv.UseOffice(o)
	}
	h := &http.Server{
		Addr:              *listening,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Info("front prêt", "adresse", "http://"+*listening+*prefix+"/", "demo", *modeDemo, "zimbra", *serverZimbra)
	if err := h.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("serveur", "err", err)
		os.Exit(1)
	}
}

// openOffice reads the secret from a file: on a command line, anyone on the machine could read it.
func openOffice(public, front, secretFile, keyFile string) (*office.Office, error) {
	if front == "" || secretFile == "" || keyFile == "" {
		return nil, errors.New("-office demande aussi -office-front, -office-secret et -office-cle")
	}
	secret, err := os.ReadFile(secretFile)
	if err != nil {
		return nil, err
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, err
	}
	return office.New(office.Config{PublicURL: public, FrontURL: front, Secret: bytes.TrimSpace(secret), SealKey: bytes.TrimSpace(key)})
}

// verifyZimbra rejects an address that would send passwords and tokens in clear over the
// network: HTTPS required, except to the machine itself.
func verifyZimbra(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return fmt.Errorf("adresse illisible : %q", address)
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("l'adresse s'arrête au serveur, sans chemin (%q)", u.Path)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if h := u.Hostname(); h == "localhost" || net.ParseIP(h).IsLoopback() {
			return nil
		}
		return fmt.Errorf("http seulement vers la machine elle-même ; ailleurs, https")
	}
	return fmt.Errorf("schéma %q : https attendu", u.Scheme)
}
