package transfer
import(
 "context"
 "io"
 "os"
 "path/filepath"
 "testing"
 "github.com/hctty27/telegram-backup/internal/disk"
)
func TestStageAndCleanup(t *testing.T){
 root:=t.TempDir()
 if e:=os.Chmod(root,0700);e!=nil{t.Fatal(e)}
 q,_:=disk.New(100,10,func()(disk.Usage,error){return disk.Usage{Free:100},nil})
 fetch:=func(_ context.Context,w io.Writer)error{_,e:=io.WriteString(w,"abc");return e}
 if _,e:=Stage(context.Background(),root,1,2,q,fetch);e==nil{t.Fatal("oversized fetch accepted")}
 if _,e:=os.Stat(filepath.Join(root,"1.media"));!os.IsNotExist(e){t.Fatal("partial published")}
 p,e:=Stage(context.Background(),root,1,3,q,fetch);if e!=nil{t.Fatal(e)}
 if _,e:=Stage(context.Background(),root,1,3,q,fetch);e==nil{t.Fatal("overwrote staged file")}
 if e:=CleanupVerified(root,2,p);e==nil{t.Fatal("deleted wrong file")}
 if e:=CleanupVerified(root,1,p);e!=nil{t.Fatal(e)}
 if e:=CleanupVerified(root,1,p);e!=nil{t.Fatal(e)}
}

 
func TestCleanupExcluded(t *testing.T){
 root:=t.TempDir()
 if err:=os.Chmod(root,0700);err!=nil{t.Fatal(err)}
 id:=int64(7)
 media:=filepath.Join(root,"7.media")
 part:=filepath.Join(root,"7.resume.part")
 meta:=filepath.Join(root,"7.resume.json")
 for _,p:=range []string{media,part,meta}{
  if err:=os.WriteFile(p,[]byte("abc"),0600);err!=nil{t.Fatal(err)}
 }
 removed,err:=CleanupExcluded(root,id,media)
 if err!=nil||removed<=0{t.Fatalf("cleanup excluded: removed=%d err=%v",removed,err)}
 for _,p:=range []string{media,part,meta}{
  if _,err=os.Stat(p);!os.IsNotExist(err){t.Fatalf("excluded staging file remains: %s (%v)",p,err)}
 }
 if err=os.WriteFile(part,[]byte("partial"),0600);err!=nil{t.Fatal(err)}
 resumeMu.Lock();activeResumes[part]=true;resumeMu.Unlock()
 if _,err=CleanupExcluded(root,id,"");err!=ErrResumeActive{t.Fatalf("active resume cleanup error: %v",err)}
 resumeMu.Lock();delete(activeResumes,part);resumeMu.Unlock()
 if _,err=CleanupExcluded(root,id,filepath.Join(root,"wrong.media"));err==nil{t.Fatal("accepted an unexpected stored path")}
}
