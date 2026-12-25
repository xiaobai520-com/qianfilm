"""Offline CPU transcription. JSON stdout only; audio never leaves this server."""
import argparse,json,sys
from faster_whisper import WhisperModel
from faster_whisper.audio import decode_audio
from faster_whisper.vad import get_speech_timestamps,VadOptions
p=argparse.ArgumentParser();p.add_argument('--model',required=True);p.add_argument('--audio',required=True);p.add_argument('--hint',default='');p.add_argument('--language',choices=('zh','en','ja','ko'));a=p.parse_args()
model=WhisperModel(a.model,device='cpu',compute_type='int8',cpu_threads=2,num_workers=1,local_files_only=True)
audio=decode_audio(a.audio,sampling_rate=16000)
voice=get_speech_timestamps(audio,VadOptions(min_silence_duration_ms=300,speech_pad_ms=50))
turns=[]
for part in voice:
 if turns and (part['start']-turns[-1]['end'])/16000<=1.2:turns[-1]['end']=part['end']
 else:turns.append(dict(part))
segments=[];language=''
for part in turns:
 origin=max(0,part['start']/16000-.12);limit=min(len(audio),part['end']+1920)
 result,info=model.transcribe(audio[int(origin*16000):limit],language=a.language,beam_size=5,word_timestamps=True,vad_filter=False,condition_on_previous_text=False,initial_prompt=a.hint or None)
 language=info.language
 segments.extend((origin,segment) for segment in result)

cues=[]
for origin,segment in segments:
 words=list(segment.words or [])
 if not words:continue
 chunk='';start=None;end=None
 for word in words:
  if start is not None and (word.start+origin-end>.55 or len(chunk)>26):
   cues.append({'text':chunk.strip(),'start':round(start,3),'end':round(end,3)});chunk='';start=None
  if start is None:start=word.start+origin
  chunk+=word.word;end=word.end+origin
  if chunk.rstrip().endswith(('。','！','？','!','?')):
   if end>start:cues.append({'text':chunk.strip(),'start':round(start,3),'end':round(end,3)})
   chunk='';start=None
 if chunk.strip() and end>start:cues.append({'text':chunk.strip(),'start':round(start,3),'end':round(end,3)})
for cue in cues:
 hits=[part for part in voice if part['end']/16000>cue['start'] and part['start']/16000<cue['end']]
 if hits:cue['start']=round(max(cue['start'],hits[0]['start']/16000),3);cue['end']=round(min(cue['end'],hits[-1]['end']/16000),3)
cues=[cue for cue in cues if cue['end']>cue['start']]

# Go reads JSON as UTF-8. A Windows pipe can otherwise use a legacy code page.
result = json.dumps({'language': language, 'cues': cues}, ensure_ascii=False)
sys.stdout.buffer.write(result.encode('utf-8') + b'\n')
