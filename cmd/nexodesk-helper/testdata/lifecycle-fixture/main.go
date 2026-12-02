// This disposable process fixture has no networking, enrollment or power code.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	exe,_:=os.Executable(); id:=""
	for i,arg:=range os.Args { if arg=="--rustdesk-id" && i+1<len(os.Args) { id=os.Args[i+1] } }
	path:=filepath.Join(filepath.Dir(exe),"launches.jsonl")
	previous,_:=os.ReadFile(path)
	record,_:=json.Marshal(map[string]any{"id":id,"pid":os.Getpid()})
	f,err:=os.OpenFile(path,os.O_CREATE|os.O_APPEND|os.O_WRONLY,0600); if err!=nil { os.Exit(2) }
	_,_=f.Write(append(record,'\n'));_=f.Close()
	if id=="123456789" || id=="333333333" || id=="444444444" && !strings.Contains(string(previous),id) {
		time.Sleep(40*time.Millisecond)
		if id=="333333333" { _,_=os.Stdout.WriteString(`{"status":"rebind_required"}`);os.Exit(3) }
		os.Exit(1)
	}
	time.Sleep(45*time.Second)
}
