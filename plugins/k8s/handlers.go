package k8splugin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/roundjob/roundjob/internal/k8s/cronjob"
	"github.com/roundjob/roundjob/internal/store"
)

var clusterNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

type clusterBody struct {
	Name               string `json:"name"`
	APIServer          string `json:"apiServer"`
	KubeconfigPath     string `json:"kubeconfigPath"`
	InCluster          bool   `json:"inCluster"`
	NamespaceAllowlist string `json:"namespaceAllowlist"`
	Token              string `json:"token"`
	BearerToken        string `json:"bearerToken"`
	Kubeconfig         string `json:"kubeconfig"`
	ClientCertificate  string `json:"clientCertificate"`
	Password           string `json:"password"`
}

func (p *Plugin) k8sReady(w http.ResponseWriter) bool {
	if !p.enabled || p.svc == nil {
		writeErr(w, http.StatusServiceUnavailable, "kubernetes control plane is disabled")
		return false
	}
	return true
}

func (p *Plugin) listClusters(w http.ResponseWriter, r *http.Request) {
	items, err := p.repo.ListClusters(r.Context())
	if err != nil {
		p.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (p *Plugin) getCluster(w http.ResponseWriter, r *http.Request) {
	c, err := p.repo.GetClusterByName(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		p.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (p *Plugin) createCluster(w http.ResponseWriter, r *http.Request) {
	c, ok := p.readCluster(w, r, "")
	if !ok {
		return
	}
	out, err := p.repo.CreateCluster(r.Context(), c)
	if err != nil {
		p.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (p *Plugin) updateCluster(w http.ResponseWriter, r *http.Request) {
	c, ok := p.readCluster(w, r, chi.URLParam(r, "name"))
	if !ok {
		return
	}
	cur, err := p.repo.GetClusterByName(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		p.mapStore(w, err)
		return
	}
	c.ID = cur.ID
	out, err := p.repo.UpdateCluster(r.Context(), c)
	if err != nil {
		p.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (p *Plugin) deleteCluster(w http.ResponseWriter, r *http.Request) {
	cur, err := p.repo.GetClusterByName(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		p.mapStore(w, err)
		return
	}
	if err := p.repo.DeleteCluster(r.Context(), cur.ID); err != nil {
		p.mapStore(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (p *Plugin) readCluster(w http.ResponseWriter, r *http.Request, pathName string) (store.Cluster, bool) {
	var body clusterBody
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return store.Cluster{}, false
	}
	if body.Token != "" || body.BearerToken != "" || body.Kubeconfig != "" || body.ClientCertificate != "" || body.Password != "" {
		writeErr(w, http.StatusBadRequest, "secrets must be files, environment, or Kubernetes Secrets, never the database")
		return store.Cluster{}, false
	}
	if pathName != "" {
		body.Name = pathName
	}
	body.Name = strings.TrimSpace(body.Name)
	body.APIServer = strings.TrimSpace(body.APIServer)
	body.KubeconfigPath = strings.TrimSpace(body.KubeconfigPath)
	body.NamespaceAllowlist = strings.TrimSpace(body.NamespaceAllowlist)
	if !clusterNameRe.MatchString(body.Name) {
		writeErr(w, http.StatusBadRequest, "cluster name must be a DNS label")
		return store.Cluster{}, false
	}
	if !body.InCluster && body.KubeconfigPath == "" {
		writeErr(w, http.StatusBadRequest, "set kubeconfigPath or inCluster; do not put credentials in apiServer")
		return store.Cluster{}, false
	}
	return store.Cluster{
		Name: body.Name, APIServer: body.APIServer, KubeconfigPath: body.KubeconfigPath,
		InCluster: body.InCluster, NamespaceAllowlist: body.NamespaceAllowlist,
	}, true
}

func (p *Plugin) listCronJobs(w http.ResponseWriter, r *http.Request) {
	if !p.k8sReady(w) {
		return
	}
	items, err := p.svc.List(r.Context(), r.URL.Query().Get("cluster"), r.URL.Query().Get("namespace"))
	if err != nil {
		p.mapK8s(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (p *Plugin) getCronJob(w http.ResponseWriter, r *http.Request) {
	if !p.k8sReady(w) {
		return
	}
	view, err := p.svc.Get(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
	if err != nil {
		p.mapK8s(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (p *Plugin) updateCronJob(w http.ResponseWriter, r *http.Request) {
	if !p.k8sReady(w) {
		return
	}
	var upd cronjob.Update
	if err := readJSON(r, &upd); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	view, err := p.svc.Update(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"), upd)
	if err != nil {
		p.mapK8s(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (p *Plugin) suspendCronJob(suspend bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !p.k8sReady(w) {
			return
		}
		var (
			view cronjob.View
			err  error
		)
		if suspend {
			view, err = p.svc.Suspend(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		} else {
			view, err = p.svc.Resume(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		}
		if err != nil {
			p.mapK8s(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

func (p *Plugin) triggerCronJob(w http.ResponseWriter, r *http.Request) {
	if !p.k8sReady(w) {
		return
	}
	name, err := p.svc.Trigger(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
	if err != nil {
		p.mapK8s(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"jobName": name})
}

func (p *Plugin) mapK8s(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		return
	case apierrors.IsNotFound(err):
		writeErr(w, http.StatusNotFound, "not found")
	case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
		writeErr(w, http.StatusBadGateway, err.Error())
	default:
		msg := err.Error()
		if strings.Contains(msg, "allow-list") || strings.Contains(msg, "outside the allow-list") || strings.Contains(msg, "schedule") || strings.Contains(msg, "invalid namespace") {
			writeErr(w, http.StatusBadRequest, msg)
			return
		}
		if strings.Contains(msg, "not found") {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		if p.logger != nil {
			p.logger.Error("k8s", "err", err)
		}
		writeErr(w, http.StatusBadGateway, msg)
	}
}

func (p *Plugin) mapStore(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "not found")
	case errors.Is(err, store.ErrConflict):
		writeErr(w, http.StatusConflict, "conflict")
	case errors.Is(err, store.ErrInUse):
		writeErr(w, http.StatusConflict, "still referenced by jobs")
	default:
		if p.logger != nil {
			p.logger.Error("store", "err", err)
		}
		writeErr(w, http.StatusInternalServerError, "internal error")
	}
}

func readJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
