import json,glob,os,sys
def load(d): return {os.path.basename(f):json.load(open(f,encoding='utf-8'))['header'] for f in glob.glob(d+'/*.json')}
b=load('review-evidence/headers-baseline'); a=load('review-evidence/'+sys.argv[1])
n=0
for k in sorted(b):
    x,y=b[k],a.get(k)
    if not x or not y: continue
    n+=1
    if y['height']>x['height']+2 or y['rows']>x['rows'] or y['widest']>x['widest']+8:
        print(k.split('.')[0],k.split('.')[2],'h',x['height'],'->',y['height'],'rows',x['rows'],'->',y['rows'],'widest',x['widest'],'->',y['widest'])
print('compared',n)
