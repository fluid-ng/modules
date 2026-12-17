// SPDX-License-Identifier: AGPL-3.0-or-later

package zimbra

// Servers, the global configuration and volumes (docs/admin/conception.md, § 4, slice 3). Shapes
// from zm-mailbox: GetServer.encodeServer (applyConfig, attributes the administrator may not read
// sent with pd), GetAllConfig, and VolumeInfo for GetAllVolumes, which acts on the server that
// handles it: the request goes to the server it is about through targetServer.

import (
	"context"
	"errors"
	"strconv"

	"github.com/fluid-ng/modules/front/internal/admin"
)

func serverOf(o adminObject) admin.Server {
	return admin.Server{ID: o.ID, Name: o.Name, Attrs: o.attrs(), Denied: o.denied()}
}

// Servers reads GetAllServersResponse, without the global configuration applied: the list shows
// what each server sets itself (services installed and enabled are the server's only).
func (s *AdminStore) Servers(ctx context.Context) ([]admin.Server, error) {
	var rep struct {
		Server []adminObject `json:"server"`
	}
	if err := s.call(ctx, "GetAllServers", map[string]any{"applyConfig": false}, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.Server, 0, len(rep.Server))
	for _, x := range rep.Server {
		out = append(out, serverOf(x))
	}
	return out, nil
}

func (s *AdminStore) getServer(ctx context.Context, by, key string, applyConfig bool) (admin.Server, error) {
	var rep struct {
		Server one[adminObject] `json:"server"`
	}
	if err := s.call(ctx, "GetServer", map[string]any{"server": map[string]any{"by": by, "_content": key},
		"applyConfig": applyConfig}, &rep); err != nil {
		return admin.Server{}, err
	}
	if rep.Server.v.ID == "" {
		return admin.Server{}, errors.New("zimbra: server without an identifier in the response")
	}
	return serverOf(rep.Server.v), nil
}

// Server reads a server twice: its own values, then those it runs with.
func (s *AdminStore) Server(ctx context.Context, name string) (*admin.Server, error) {
	return s.server(ctx, "name", name)
}

func (s *AdminStore) server(ctx context.Context, by, key string) (*admin.Server, error) {
	own, err := s.getServer(ctx, by, key, false)
	if err != nil {
		return nil, err
	}
	eff, err := s.getServer(ctx, "id", own.ID, true)
	if err != nil {
		return nil, err
	}
	own.Effective = eff.Attrs
	return &own, nil
}

// ModifyServer sends the changes, then reads the server again: ModifyServerResponse carries the
// values with the global configuration applied, which would not tell an unset value from a set one.
// The change has gone through: if this reading fails, the server comes back with its id and the
// name of the answer, without attributes, which the console reads as unknown, and without error.
func (s *AdminStore) ModifyServer(ctx context.Context, id string, attrs admin.Attrs) (*admin.Server, error) {
	var rep struct {
		Server one[adminObject] `json:"server"`
	}
	if err := s.call(ctx, "ModifyServer", map[string]any{"id": id, "a": attrList(attrs)}, &rep); err != nil {
		return nil, err
	}
	if sv, err := s.server(ctx, "id", id); err == nil {
		return sv, nil
	}
	return &admin.Server{ID: id, Name: rep.Server.v.Name}, nil
}

// GlobalConfig reads GetAllConfigResponse: the attributes, at the top of the response, pd for
// those the administrator may not read.
func (s *AdminStore) GlobalConfig(ctx context.Context) (*admin.Config, error) {
	var rep adminObject
	if err := s.call(ctx, "GetAllConfig", nil, &rep); err != nil {
		return nil, err
	}
	return &admin.Config{Attrs: rep.attrs(), Denied: rep.denied()}, nil
}

// ModifyConfig sends the changes, then reads the configuration again. The change has gone
// through: if this reading fails, the configuration comes back without attributes, which the
// console reads as unknown, and without error.
func (s *AdminStore) ModifyConfig(ctx context.Context, attrs admin.Attrs) (*admin.Config, error) {
	if err := s.call(ctx, "ModifyConfig", map[string]any{"a": attrList(attrs)}, nil); err != nil {
		return nil, err
	}
	if cfg, err := s.GlobalConfig(ctx); err == nil {
		return cfg, nil
	}
	return &admin.Config{}, nil
}

// Volumes reads GetAllVolumesResponse on the server itself.
func (s *AdminStore) Volumes(ctx context.Context, serverID string) ([]admin.Volume, error) {
	var rep struct {
		Volume []struct {
			ID        whole  `json:"id"`
			Name      string `json:"name"`
			Path      string `json:"rootpath"`
			Type      whole  `json:"type"`
			Compress  flag   `json:"compressBlobs"`
			Threshold whole  `json:"compressionThreshold"`
			Current   flag   `json:"current"`
		} `json:"volume"`
	}
	if err := s.c.CallOn(ctx, admin.Token(ctx), nsAdmin, "GetAllVolumes", serverID, nil, &rep); err != nil {
		return nil, err
	}
	out := make([]admin.Volume, 0, len(rep.Volume))
	for _, v := range rep.Volume {
		out = append(out, admin.Volume{ID: strconv.FormatInt(int64(v.ID), 10), Name: v.Name, Path: v.Path, Type: int(v.Type),
			Compress: bool(v.Compress), Threshold: int64(v.Threshold), Current: bool(v.Current)})
	}
	return out, nil
}
