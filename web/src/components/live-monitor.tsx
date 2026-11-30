import {useEffect,useState} from "react"
import {Activity,HardDrive} from "lucide-react"
import {Card} from "@/components/ui/card"
import {apiFetch} from "@/lib/api"

type Disk={staged_bytes:number;free_bytes:number;quota_bytes:number;reserve_bytes:number;promised_bytes:number;available_bytes:number}
type Transfer={id:string;media_id:string;stage:string;phase?:string;phase_since?:string;bytes:number;sent_bytes?:number;total:number;speed:number}
type Snapshot={disk:Disk|null;transfers:Transfer[]}
function size(n:number){
 if(!Number.isFinite(n)||n<0)return "—"
 if(n===0)return "0 B"
 const u=["B","KiB","MiB","GiB","TiB"],i=Math.min(4,Math.max(0,Math.floor(Math.log(n)/Math.log(1024))))
 return (n/1024**i).toFixed(i?1:0)+" "+u[i]
}
const phaseLabels:Record<string,string>={preparing:"准备文件及磁盘空间",waiting_telegram:"等待 Telegram 请求调度",message_lookup:"获取 Telegram 原消息",connecting_dc:"连接文件数据中心",downloading:"正在下载",waiting_storage:"等待云盘传输权限",hashing:"计算本地文件摘要",checking_remote:"检查云端路径及文件冲突",uploading:"正在上传",awaiting_acknowledgement:"等待 Google Drive 确认分片",verifying:"校验云端文件",finalizing:"保存下载断点及文件"}
function isMoving(t:Transfer){return t.phase?t.phase==="downloading"||t.phase==="uploading":t.speed>0}
function transferBytes(t:Transfer){return t.stage==="upload"?Math.max(t.bytes,t.sent_bytes??t.bytes):t.bytes}
function phaseLabel(t:Transfer){
 if(!t.phase)return t.speed>0?"传输中":"等待或准备中"
 if(t.phase==="awaiting_acknowledgement")return "分片已发送，等待 Google Drive 确认"
 if(t.phase==="uploading"&&(t.sent_bytes??t.bytes)>t.bytes)return "正在发送上传分片"
 if(isMoving(t)&&t.speed<=0)return transferBytes(t)>=t.total&&t.total>0?"等待传输确认":"传输阶段 · 暂无数据进展"
 return phaseLabels[t.phase]||"处理中"
}
function speedLabel(t:Transfer,connected:boolean){
 if(!connected)return "—"
 if(t.phase==="awaiting_acknowledgement")return "0 B/s"
 return isMoving(t)?size(t.speed)+"/s":"—"
}
function useMonitor(enabled:boolean){
 const [snapshot,setSnapshot]=useState<Snapshot|null>(null)
 const [connected,setConnected]=useState(false)
 useEffect(()=>{
  if(!enabled)return
  let stopped=false
  let controller:AbortController|undefined
  let retry:ReturnType<typeof setTimeout>|undefined
  let failures=0
  async function connect(){
   controller=new AbortController()
   let reader:ReadableStreamDefaultReader<Uint8Array>|undefined
   try{
    const res=await apiFetch("monitor/events",{headers:{Accept:"text/event-stream"},signal:controller.signal})
    if(!res.ok||!res.body)throw new Error("stream unavailable")
    reader=res.body.getReader()
    const decoder=new TextDecoder()
    let pending=""
    while(!stopped){
     const {done,value}=await reader.read()
     if(done)break
     pending+=decoder.decode(value,{stream:true})
     if(pending.length>256*1024)throw new Error("stream frame too large")
     let end:number
     while((end=pending.indexOf("\n\n"))!==-1){
      const frame=pending.slice(0,end);pending=pending.slice(end+2)
      const line=frame.split("\n").find(s=>s.startsWith("data: "))
      if(!line)continue
      const next=JSON.parse(line.slice(6)) as Snapshot
      if(!Array.isArray(next.transfers))throw new Error("invalid snapshot")
      if(!stopped){setSnapshot(next);setConnected(true);failures=0}
     }
    }
   }catch{ /* network errors are handled by reconnect; never log credentials */ }
   finally{
    if(reader){try{await reader.cancel()}catch{}reader.releaseLock()}
    if(!stopped){
     setConnected(false)
     const delay=Math.min(15000,1000*2**Math.min(failures++,4))
     retry=setTimeout(()=>void connect(),delay)
    }
   }
  }
  setSnapshot(null);setConnected(false);void connect()
  return ()=>{stopped=true;controller?.abort();if(retry)clearTimeout(retry)}
 },[enabled])
 return {snapshot,connected}
}
function Bar({n,total,label}:{n:number;total:number;label:string}){
 const percent=total>0?Math.max(0,Math.min(100,n/total*100)):0
 return <div className="h-2 overflow-hidden rounded-full bg-background ring-1 ring-border" role="progressbar" aria-label={label} aria-valuenow={Math.round(percent)} aria-valuemin={0} aria-valuemax={100}><div className="h-full rounded-full bg-blue-600 transition-[width]" style={{width:percent+"%"}}/></div>
}
export function LiveMonitor({enabled}:{enabled:boolean}){
 const {snapshot,connected}=useMonitor(enabled)
 if(!enabled)return null
 const disk=snapshot?.disk
 const transfers=snapshot?.transfers||[]
 const downloadSpeed=transfers.filter(t=>t.stage==="download"&&isMoving(t)).reduce((n,t)=>n+Math.max(0,t.speed||0),0)
 const uploadSpeed=transfers.filter(t=>t.stage==="upload"&&isMoving(t)).reduce((n,t)=>n+Math.max(0,t.speed||0),0)
 function eta(t:Transfer){const bytes=transferBytes(t);if(!connected||!isMoving(t)||t.speed<=0||t.total<=0||bytes>=t.total)return "—";const seconds=Math.ceil((t.total-bytes)/t.speed);if(!Number.isFinite(seconds))return "—";return seconds<60?seconds+" 秒":seconds<3600?Math.ceil(seconds/60)+" 分钟":(seconds/3600).toFixed(1)+" 小时"}
 function progressText(t:Transfer){
  const bytes=transferBytes(t)
  const total=t.total>0?size(t.total):"未知大小"
  const percent=t.total>0?Math.min(100,Math.round(bytes/t.total*100))+"%":"进度未知"
  const sent=t.sent_bytes??t.bytes
  const amount=t.stage==="upload"&&sent>t.bytes?size(t.bytes)+" 已确认 · "+size(sent)+" 已发送":size(bytes)
  return amount+" / "+total+" · "+percent
 }
 return <div className="grid gap-4 lg:grid-cols-2">
 <Card className="min-w-0 space-y-4 p-4 sm:p-5"><div className="flex items-center justify-between"><h2 className="flex items-center gap-2 font-medium"><HardDrive className="size-4"/>磁盘保护</h2><span className="text-xs text-muted-foreground">{connected?"实时":"等待连接"}</span></div>
 {disk?<><p className="text-2xl font-semibold tabular-nums">{size(disk.staged_bytes)} <span className="text-sm font-normal text-muted-foreground">/ {size(disk.quota_bytes)}</span></p><Bar n={disk.staged_bytes} total={disk.quota_bytes} label="暂存空间"/><dl className="grid grid-cols-2 gap-3 text-sm">{[["磁盘剩余",disk.free_bytes],["系统保留",disk.reserve_bytes],["任务预留",disk.promised_bytes],["可新增下载",disk.available_bytes]].map(([label,n])=><div key={String(label)}><dt className="text-xs text-muted-foreground">{label}</dt><dd className="mt-1 tabular-nums">{size(Number(n))}</dd></div>)}</dl>{disk.available_bytes===0&&<p className="text-sm text-amber-600">磁盘空间不足，暂停接纳新的下载；上传和清理仍可继续。</p>}</>:<p className="text-sm text-muted-foreground">等待磁盘测量数据。</p>}</Card>
 <Card className="min-w-0 space-y-4 p-4 sm:p-5"><div className="flex items-center justify-between"><h2 className="flex items-center gap-2 font-medium"><Activity className="size-4"/>实时传输</h2><span className="text-xs text-muted-foreground">{connected?"已连接":"重连中"}</span></div>
 <div className="grid grid-cols-2 gap-2"><div className="min-w-0 rounded-lg border border-border bg-background p-3"><p className="text-xs text-muted-foreground">下载总速度</p><p className="mt-1 break-words font-semibold tabular-nums text-primary">{connected?size(downloadSpeed)+"/s":"—"}</p></div><div className="min-w-0 rounded-lg border border-border bg-background p-3"><p className="text-xs text-muted-foreground">上传总速度</p><p className="mt-1 break-words font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">{connected?size(uploadSpeed)+"/s":"—"}</p></div></div>
 {!snapshot?.transfers.length?<p className="py-6 text-center text-sm text-muted-foreground">{connected?"暂无活跃传输":"等待监控数据"}</p>:snapshot.transfers.map(t=><div key={t.id} className="space-y-2 border-t border-border pt-3"><div className="flex flex-wrap justify-between gap-2 text-sm"><span className="min-w-0 break-all">{t.stage==="download"?"下载":t.stage==="upload"?"上传":t.stage==="verify"?"校验":t.stage} · #{t.media_id}</span><span className="tabular-nums">{speedLabel(t,connected)}</span></div><div className="flex flex-wrap items-center gap-2 text-xs"><span className={isMoving(t)&&t.speed>0?"text-emerald-600 dark:text-emerald-400":"text-muted-foreground"}>{phaseLabel(t)}</span></div><Bar n={transferBytes(t)} total={t.total} label={"媒体 "+t.media_id}/><p className="text-xs text-muted-foreground">{progressText(t)}{isMoving(t)&&t.speed>0? " · 预计剩余 "+eta(t):""}</p></div>)}
 <p className="text-xs text-muted-foreground">此处只展示 Worker 已领取的任务；限流冷却、磁盘不足等已延迟的任务请查看任务中心。</p>
 {!connected&&snapshot&&<p className="text-xs text-amber-600">连接已断开，显示最后一次快照。</p>}</Card>
 </div>
}
