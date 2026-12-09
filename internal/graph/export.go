package graph

import (
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type graphMLDocument struct {
	XMLName xml.Name        `xml:"graphml"`
	Xmlns   string          `xml:"xmlns,attr"`
	XSI     string          `xml:"xmlns:xsi,attr"`
	Schema  string          `xml:"xsi:schemaLocation,attr"`
	Keys    []graphMLKey    `xml:"key"`
	Graph   graphMLGraphDef `xml:"graph"`
}

type graphMLKey struct {
	ID       string `xml:"id,attr"`
	For      string `xml:"for,attr"`
	AttrName string `xml:"attr.name,attr"`
	AttrType string `xml:"attr.type,attr"`
}

type graphMLGraphDef struct {
	ID          string        `xml:"id,attr"`
	EdgeDefault string        `xml:"edgedefault,attr"`
	Nodes       []graphMLNode `xml:"node"`
	Edges       []graphMLEdge `xml:"edge"`
}

type graphMLNode struct {
	ID   string        `xml:"id,attr"`
	Data []graphMLData `xml:"data"`
}

type graphMLEdge struct {
	ID     string        `xml:"id,attr"`
	Source string        `xml:"source,attr"`
	Target string        `xml:"target,attr"`
	Data   []graphMLData `xml:"data"`
}

type graphMLData struct {
	Key   string `xml:"key,attr"`
	Value string `xml:",chardata"`
}

// ExportGraphML writes the filtered knowledge graph as GraphML XML.
func ExportGraphML(g *Service, filter FolderKindTagFilter, audience string, w io.Writer) error {
	if g == nil {
		return errors.New("graph service is nil")
	}
	if w == nil {
		return errors.New("writer is nil")
	}

	payload, err := g.FullGraph(filter, audience)
	if err != nil {
		return err
	}

	doc := graphMLDocument{
		Xmlns:  "http://graphml.graphdrawing.org/xmlns",
		XSI:    "http://www.w3.org/2001/XMLSchema-instance",
		Schema: "http://graphml.graphdrawing.org/xmlns http://graphml.graphdrawing.org/xmlns/1.0/graphml.xsd",
		Keys: []graphMLKey{
			{ID: "d0", For: "node", AttrName: "title", AttrType: "string"},
			{ID: "d1", For: "node", AttrName: "kind", AttrType: "string"},
			{ID: "d2", For: "node", AttrName: "status", AttrType: "string"},
			{ID: "d3", For: "node", AttrName: "visibility", AttrType: "string"},
			{ID: "d4", For: "node", AttrName: "tags", AttrType: "string"},
			{ID: "d5", For: "node", AttrName: "in_degree", AttrType: "int"},
			{ID: "d6", For: "node", AttrName: "out_degree", AttrType: "int"},
			{ID: "d7", For: "edge", AttrName: "relation", AttrType: "string"},
			{ID: "d8", For: "edge", AttrName: "line", AttrType: "int"},
		},
		Graph: graphMLGraphDef{
			ID:          "kernmd",
			EdgeDefault: "directed",
			Nodes:       make([]graphMLNode, 0, len(payload.Nodes)),
			Edges:       make([]graphMLEdge, 0, len(payload.Edges)),
		},
	}

	for _, n := range payload.Nodes {
		data := []graphMLData{
			{Key: "d0", Value: n.Title},
			{Key: "d3", Value: n.Visibility},
			{Key: "d5", Value: strconv.Itoa(n.InDegree)},
			{Key: "d6", Value: strconv.Itoa(n.OutDegree)},
		}
		if n.Kind != "" {
			data = append(data, graphMLData{Key: "d1", Value: n.Kind})
		}
		if n.Status != "" {
			data = append(data, graphMLData{Key: "d2", Value: n.Status})
		}
		if len(n.Tags) > 0 {
			data = append(data, graphMLData{Key: "d4", Value: strings.Join(n.Tags, ",")})
		}
		doc.Graph.Nodes = append(doc.Graph.Nodes, graphMLNode{
			ID:   n.Path,
			Data: data,
		})
	}

	for i, e := range payload.Edges {
		doc.Graph.Edges = append(doc.Graph.Edges, graphMLEdge{
			ID:     fmt.Sprintf("e%d", i),
			Source: e.Source,
			Target: e.Target,
			Data: []graphMLData{
				{Key: "d7", Value: e.Relation},
				{Key: "d8", Value: strconv.Itoa(e.Line)},
			},
		})
	}

	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}
	return enc.Flush()
}

// ExportCSV writes the filtered knowledge graph nodes and edges as CSV.
func ExportCSV(g *Service, filter FolderKindTagFilter, audience string, w io.Writer) error {
	if g == nil {
		return errors.New("graph service is nil")
	}
	if w == nil {
		return errors.New("writer is nil")
	}

	payload, err := g.FullGraph(filter, audience)
	if err != nil {
		return err
	}

	cw := csv.NewWriter(w)
	if err := cw.Write([]string{
		"record_type", "source", "target", "relation", "line",
		"title", "kind", "status", "visibility", "tags", "in_degree", "out_degree",
	}); err != nil {
		return err
	}

	for _, n := range payload.Nodes {
		if err := cw.Write([]string{
			"node",
			n.Path,
			"",
			"",
			"",
			n.Title,
			n.Kind,
			n.Status,
			n.Visibility,
			strings.Join(n.Tags, ";"),
			strconv.Itoa(n.InDegree),
			strconv.Itoa(n.OutDegree),
		}); err != nil {
			return err
		}
	}

	for _, e := range payload.Edges {
		if err := cw.Write([]string{
			"edge",
			e.Source,
			e.Target,
			e.Relation,
			strconv.Itoa(e.Line),
			"",
			"",
			"",
			"",
			"",
			"",
			"",
		}); err != nil {
			return err
		}
	}

	cw.Flush()
	return cw.Error()
}
