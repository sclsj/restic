// Hosted benchmark only. All inputs are synthetic single-block regular files.
#include <sys/attr.h>
#include <sys/stat.h>
#include <fcntl.h>
#include <unistd.h>
#include <assert.h>
#include <time.h>
#include <string.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <errno.h>

struct __attribute__((packed,aligned(4))) row {
    uint32_t length;
    attribute_set_t returned;
    attrreference_t name;
    uint32_t generation;
};
struct __attribute__((packed,aligned(4))) direct {
    uint32_t length;
    attribute_set_t returned;
    uint32_t generation;
};
static uint64_t now(void) { return clock_gettime_nsec_np(CLOCK_MONOTONIC); }
static struct attrlist attrs = {.bitmapcount = ATTR_BIT_MAP_COUNT, .commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_GEN_COUNT};
static int single(const char *p) {
    struct direct d = {0};
    if (getattrlist(p, &attrs, &d, sizeof(d), FSOPT_NOFOLLOW | FSOPT_ATTR_CMN_EXTENDED) || d.length != sizeof(d) || !(d.returned.commonattr & ATTR_CMN_GEN_COUNT)) return -1;
    return d.generation;
}
static int bulk(const char *dir, int expected, int report) {
    struct attrlist a = attrs;
    a.commonattr |= ATTR_CMN_NAME;
    int fd = open(dir,O_RDONLY|O_DIRECTORY|O_NOFOLLOW);
    assert(fd>=0);
    char buf[65536] __attribute__((aligned(8)));
    int n=0, count=0, zeros=0;
    while ((n=getattrlistbulk(fd,&a,buf,sizeof(buf),FSOPT_ATTR_CMN_EXTENDED))>0) {
        size_t pos=0;
        for (int i=0;i<n;i++) {
            assert(pos+sizeof(struct row)<=sizeof(buf));
            struct row *r=(void*)(buf+pos);
            assert(r->length && pos+r->length<=sizeof(buf));
            pos+=r->length;
            if (r->length<sizeof(*r) || (r->returned.commonattr & a.commonattr)!=a.commonattr) continue;
            if (report) {
                char p[4096];
                snprintf(p,sizeof(p),"%s/data",dir);
                printf("SIGNAL %s direct=%d bulk=%u\n",dir,single(p),r->generation);
            }
            zeros+=r->generation==0;
            count++;
        }
    }
    close(fd);
    if (count!=expected || n<0) return -1;
    return zeros;
}
static off_t physical(const char *path) {
    int fd=open(path,O_RDONLY|O_NOFOLLOW);
    if (fd<0) return -1;
    struct log2phys a={.l2p_contigbytes=4096,.l2p_devoffset=0};
    int ok=fcntl(fd,F_LOG2PHYS_EXT,&a)==0 && a.l2p_contigbytes>=4096 && a.l2p_devoffset>0;
    close(fd);
    return ok ? a.l2p_devoffset : -1;
}
int main(int argc,char **argv) {
    assert(getenv("RESTIC_EPHEMERAL_MAC") && getenv("GITHUB_ACTIONS"));
    assert(argc>=3);
    if (!strcmp(argv[1],"signal")) {
        for(int i=2;i<argc;i++) if (bulk(argv[i],1,1)<0) printf("SIGNAL %s bulk=unsupported\n",argv[i]);
        return 0;
    }
    assert(argc==5);
    char a[4096], b[4096];
    for (int pass=0;pass<2;pass++) for(int j=0;j<3;j++) {
        int m=pass ? 2-j : j;
        int invalid=0,delta=0;
        uint64_t start=now();
        for(int i=0;i<500;i++) {
            if (!m) {
                snprintf(a,sizeof(a),"%s/%03d",argv[2],i);
                snprintf(b,sizeof(b),"%s/%03d",argv[4],i);
                int x=bulk(a,100,0),y=bulk(b,100,0);
                if(x<0 || y<0) invalid+=100;
                else delta+=x+y;
                continue;
            }
            for(int k=0;k<100;k++) {
                snprintf(a,sizeof(a),"%s/%03d/%02d",argv[m==1?2:3],i,k);
                snprintf(b,sizeof(b),"%s/%03d/%02d",argv[4],i,k);
                int64_t x=m==1 ? single(a) : physical(a);
                int64_t y=m==1 ? single(b) : physical(b);
                if(x<=0 || y<=0) invalid++;
                else delta+=x!=y;
            }
        }
        printf("LAYOUT pass=%d method=%s files=50000 invalid=%d changes_or_zeros=%d ms=%.3f\n",pass,((const char *[]){"bulk-zero-only","direct-gen","physical"})[m],invalid,delta,(now()-start)/1e6);
    }
}
