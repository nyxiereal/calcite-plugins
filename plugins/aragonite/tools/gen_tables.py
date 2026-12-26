"""Writes src/dictionary.h: the coder's fixed tables and the strings a pack starts out knowing.
Part of the format: changing its output needs a new codec number.
Usage: gen_tables.py NAMES.txt > src/dictionary.h"""
import math,sys
squash=[min(65503,max(32,round(65536/(1+math.exp(-(i-2048)/256))))) for i in range(4096)]
stretch=[max(-2047,min(2047,round(math.log((i+.5)/(4096-i-.5))*256))) for i in range(4096)]
names=[l.rstrip('\n') for l in open(sys.argv[1],encoding='utf8') if l.strip()]
def rows(v,n=16):return ',\n'.join('    '+', '.join(map(str,v[i:i+n])) for i in range(0,len(v),n))
print('/* Written by tools/gen_tables.py. Part of the format: never edit it. */')
print(f'static const unsigned short SQUASH[4096] = {{\n{rows(squash)}\n}};\nstatic const short STRETCH[4096] = {{\n{rows(stretch)}\n}};')
print('static const char DICTIONARY[] =')
for n in names:print('    "'+n.replace('\\','\\\\').replace('"','\\"')+'\\0"')
print('    ;')
