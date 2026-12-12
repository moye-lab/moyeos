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
 t.Logf("catalog %d items %v",len(Catalog),cats)
}
