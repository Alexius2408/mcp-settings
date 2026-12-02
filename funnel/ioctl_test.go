package main
import "testing"
func TestIoctl(t *testing.T){ l,err:=ioctlInterfaces(); if err!=nil||len(l)==0 {t.Fatal(err,len(l))}; for _,i:=range l {t.Log(i.Name,i.AltAddrs)} }
