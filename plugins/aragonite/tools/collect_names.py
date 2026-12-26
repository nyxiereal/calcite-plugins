"""Collects the names packs start out with: what records use most, then every vanilla block and biome.
Usage: collect_names.py SERVER.jar CORPUS... > tools/names.txt"""
import sys,zipfile,struct,collections,io,re
S={1:1,2:2,3:4,4:8,5:4,6:8}
seen=collections.Counter()
def walk(b,t,p,out):
    if t in S:return p+S[t]
    if t==8:
        n=int.from_bytes(b[p:p+2],'big');out.add(b[p+2:p+2+n]);return p+2+n
    if t in(7,11,12):return p+4+{7:1,11:4,12:8}[t]*int.from_bytes(b[p:p+4],'big')
    if t==9:
        e=b[p];n=int.from_bytes(b[p+1:p+5],'big');p+=5
        for _ in range(n):p=walk(b,e,p,out)
        return p
    while b[p]:
        k=b[p];n=int.from_bytes(b[p+1:p+3],'big');out.add(b[p+3:p+3+n]);p=walk(b,k,p+3+n,out)
    return p+1
for c in sys.argv[2:]:
    f=open(c,'rb');i=0
    while h:=f.read(4):
        out=set()
        for _ in range(struct.unpack('<I',h)[0]):
            _,l=struct.unpack('<II',f.read(8));b=f.read(l);i+=1
            if i%3==0:walk(b,10,3,out)
        seen.update(out)
z=zipfile.ZipFile(sys.argv[1])
inner=[n for n in z.namelist() if re.fullmatch(r'META-INF/versions/.*\.jar',n)]
if inner:z=zipfile.ZipFile(io.BytesIO(z.read(inner[0])))
known=set()
for n in z.namelist():
    m=re.fullmatch(r'data/minecraft/(loot_table/blocks|worldgen/biome|worldgen/structure|loot_table/chests)/(.*)\.json',n)
    if m:known.add(('minecraft:'+('' if 'loot_table/chests' not in m[1] else 'chests/')+m[2]).encode())
def fine(s):
    if not s or len(s)>60 or not s.isascii() or not all(32<c<127 for c in s):return False
    if b':' in s:return s.startswith(b'minecraft:')
    return re.fullmatch(rb'[A-Za-z_][A-Za-z_]*|\d{1,2}',s) is not None
often=[s for s,k in seen.most_common() if fine(s) and k>=3]
have=set(often)
for s in often+sorted(known-have):print(s.decode())
