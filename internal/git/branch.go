/*
Package git reads branch metadata without invoking the git binary.

This file combines ref enumeration, branch upstream configuration, HEAD state,
and graph reachability into local and remote-tracking branch views.
*/
package git

import (
	"errors"
	"strings"
)

// Upstream links a local branch to its configured tracking ref.
type Upstream struct {
	Remote  string
	Merge   string
	RefName string
	OID     ObjectID
	Exists  bool
}

// Branch describes one local or remote-tracking branch.
type Branch struct {
	Name     string
	RefName  string
	OID      ObjectID
	Symref   string
	Current  bool
	Upstream *Upstream
	Ahead    int
	Behind   int
}

// BranchList holds HEAD state alongside local and remote-tracking branches.
type BranchList struct {
	Head   HeadState
	Local  []Branch
	Remote []Branch
}

// Reads local branches, remote-tracking refs, HEAD state, and tracking divergence.
func ReadBranches(info Info) (BranchList, error) {
	head, err := ReadHeadState(info)
	if err != nil {
		return BranchList{}, err
	}
	cfg, err := ReadConfig(info.CommonDir)
	if err != nil {
		return BranchList{}, err
	}
	localRefs, err := ListRefs(info.CommonDir, "refs/heads/")
	if err != nil {
		return BranchList{}, err
	}
	remoteRefs, err := ListRefs(info.CommonDir, "refs/remotes/")
	if err != nil {
		return BranchList{}, err
	}

	store := NewObjectStore(info.CommonDir)
	result := BranchList{Head: head}
	for _, ref := range localRefs {
		branch := Branch{
			Name:    strings.TrimPrefix(ref.Name, "refs/heads/"),
			RefName: ref.Name,
			OID:     ref.OID,
			Symref:  ref.Symref,
			Current: !head.Detached && !head.Unborn && head.Ref == ref.Name,
		}
		upstream, err := readBranchUpstream(info, cfg, store, &branch)
		if err != nil {
			return BranchList{}, err
		}
		branch.Upstream = upstream
		result.Local = append(result.Local, branch)
	}

	for _, ref := range remoteRefs {
		result.Remote = append(result.Remote, Branch{
			Name:    strings.TrimPrefix(ref.Name, "refs/remotes/"),
			RefName: ref.Name,
			OID:     ref.OID,
			Symref:  ref.Symref,
		})
	}

	return result, nil
}

// Resolves a branch's configured upstream ref and computes divergence when present.
func readBranchUpstream(info Info, cfg GitConfig, store *ObjectStore, branch *Branch) (*Upstream, error) {
	remote, merge, ok := cfg.Upstream(branch.Name)
	if !ok {
		return nil, nil
	}
	refName, ok := cfg.UpstreamRef(branch.Name)
	if !ok {
		return nil, nil
	}

	upstream := &Upstream{
		Remote:  remote,
		Merge:   merge,
		RefName: refName,
	}
	resolved, err := ResolveRef(info.CommonDir, refName)
	if errors.Is(err, ErrRefNotFound) {
		return upstream, nil
	}
	if err != nil {
		return nil, err
	}
	oid, err := parseObjectID(resolved)
	if err != nil {
		return nil, err
	}
	upstream.OID = oid
	upstream.Exists = true

	ahead, behind, err := CountAheadBehind(store, branch.OID, oid)
	if err != nil {
		return nil, err
	}
	branch.Ahead = ahead
	branch.Behind = behind
	return upstream, nil
}
