package api

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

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

func (s *Server) listClusters(w http.ResponseWriter, r *http.Request) {
	items, err := s.repo.ListClusters(r.Context())
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) getCluster(w http.ResponseWriter, r *http.Request) {
	c, err := s.repo.GetClusterByName(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) createCluster(w http.ResponseWriter, r *http.Request) {
	c, ok := s.readCluster(w, r, "")
	if !ok {
		return
	}
	out, err := s.repo.CreateCluster(r.Context(), c)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) updateCluster(w http.ResponseWriter, r *http.Request) {
	c, ok := s.readCluster(w, r, chi.URLParam(r, "name"))
	if !ok {
		return
	}
	cur, err := s.repo.GetClusterByName(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		s.mapStore(w, err)
		return
	}
	c.ID = cur.ID
	out, err := s.repo.UpdateCluster(r.Context(), c)
	if err != nil {
		s.mapStore(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteCluster(w http.ResponseWriter, r *http.Request) {
	cur, err := s.repo.GetClusterByName(r.Context(), chi.URLParam(r, "name"))
	if err != nil {
		s.mapStore(w, err)
		return
	}
	if err := s.repo.DeleteCluster(r.Context(), cur.ID); err != nil {
		s.mapStore(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) readCluster(w http.ResponseWriter, r *http.Request, pathName string) (store.Cluster, bool) {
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

func (s *Server) listCronJobs(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	items, err := s.k8s.List(r.Context(), r.URL.Query().Get("cluster"), r.URL.Query().Get("namespace"))
	if err != nil {
		s.mapK8s(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) getCronJob(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	view, err := s.k8s.Get(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
	if err != nil {
		s.mapK8s(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) updateCronJob(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	var upd cronjob.Update
	if err := readJSON(r, &upd); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	view, err := s.k8s.Update(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"), upd)
	if err != nil {
		s.mapK8s(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) suspendCronJob(suspend bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.k8sReady(w) {
			return
		}
		var (
			view cronjob.View
			err  error
		)
		if suspend {
			view, err = s.k8s.Suspend(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		} else {
			view, err = s.k8s.Resume(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
		}
		if err != nil {
			s.mapK8s(w, err)
			return
		}
		writeJSON(w, http.StatusOK, view)
	}
}

func (s *Server) cronJobNext(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	n := queryInt(r, "n", 5)
	schedule := r.URL.Query().Get("schedule")
	tz := strings.TrimSpace(r.URL.Query().Get("timeZone"))
	times, err := cronjob.NextTimes(schedule, tz, time.Now(), n)
	if err != nil {
		s.mapK8s(w, err)
		return
	}
	out := make([]string, len(times))
	for i, ts := range times {
		out[i] = ts.Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, map[string]any{"next": out, "timeZone": tz})
}

func (s *Server) triggerCronJob(w http.ResponseWriter, r *http.Request) {
	if !s.k8sReady(w) {
		return
	}
	name, err := s.k8s.Trigger(r.Context(), chi.URLParam(r, "cluster"), chi.URLParam(r, "namespace"), chi.URLParam(r, "name"))
	if err != nil {
		s.mapK8s(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"jobName": name})
}

func (s *Server) mapK8s(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	var input *cronjob.InputError
	switch {
	case errors.As(err, &input):
		writeErr(w, http.StatusBadRequest, input.Error())
	case errors.Is(err, store.ErrNotFound) || apierrors.IsNotFound(err):
		writeErr(w, http.StatusNotFound, "not found")
	case apierrors.IsInvalid(err) || apierrors.IsBadRequest(err):
		writeErr(w, http.StatusBadRequest, err.Error())
	case apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err):
		writeErr(w, http.StatusBadGateway, err.Error())
	default:
		msg := err.Error()
		if strings.Contains(msg, "not found") {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		s.log.Error("k8s", "err", err)
		writeErr(w, http.StatusBadGateway, msg)
	}
}
