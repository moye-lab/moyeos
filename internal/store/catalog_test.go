package store

import ("regexp";"testing")
func TestCatalog(t *testing.T){
 seen:=map[string]bool{}; cats:=map[string]int{}
 pkg:=regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+$`)
 for _,e:=range Catalog{
  if seen[e.ID]{t.Fatalf("dup %s",e.ID)}; seen[e.ID]=true; cats[e.Category]++
  switch e.Kind{
  case "apt": if !pkg.MatchString(e.Package){t.Fatalf("bad pkg %s",e.Package)}
  case "docker": if e.Image==""{t.Fatalf("no image %s",e.ID)}
  case "binary": if len(e.SHA256)!=64||e.URL==""{t.Fatalf("binary pin missing %s",e.ID)}
  case "bundle":
  default: t.Fatalf("bad kind %s",e.Kind)
  }
 }
 for _,c:=range Categories(){ if cats[c]==0{t.Fatalf("empty category %s",c)} }
 // 来源标签诚实标注：每条必须带与 kind 对应的标签，bundle
 // 核心大小不得再写成 Manager 本体的「约 2 MB」。
 for _,e:=range Catalog{
  if e.Source!=SourceLabel(e.Kind)||e.Source==""{t.Fatalf("%s source %q, want %q",e.ID,e.Source,SourceLabel(e.Kind))}
 }
 for id,want:=range map[string]string{"moyeos-mihomo-manager":"约 62 MB（含核心）","moyeos-adguard-manager":"约 36 MB（含核心）"}{
  e,ok:=ByID(id); if !ok||e.Size!=want{t.Fatalf("%s size %q, want %q",id,e.Size,want)}
 }
 t.Logf("catalog %d items %v",len(Catalog),cats)
}
