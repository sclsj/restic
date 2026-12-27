// Compiled only on disposable hosted macOS. All paths reside inside one generated directory.
#include <signal.h>
#include <aio.h>
#include <copyfile.h>
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/clonefile.h>
#include <sys/stat.h>
#include <sys/uio.h>
#include <unistd.h>
static char block[4096];
static int write_aio(int fd, int list) {
    struct aiocb a = {0};
    a.aio_fildes = fd;
    a.aio_offset = 16383;
    a.aio_buf = block;
    a.aio_nbytes = sizeof block;
    a.aio_sigevent.sigev_notify = SIGEV_NONE;
    a.aio_lio_opcode = LIO_WRITE;
    struct aiocb *group[] = {&a};
    if ((list ? lio_listio(LIO_WAIT, group, 1, NULL) : aio_write(&a)) < 0) return -1;
    while (aio_error(&a) == EINPROGRESS) usleep(1000);
    int e = aio_error(&a);
    ssize_t n = aio_return(&a);
    if (n == sizeof block && !e) return 0;
    errno = e ? e : EIO;
    return -1;
}

static int apply(const char *op) {
    int src = open("source", O_RDONLY);
    int dst = open("data", O_RDWR);
    int d = open(".", O_RDONLY|O_DIRECTORY);
    if (src<0 || dst<0 || d<0) return -1;
    memset(block,0x79,sizeof block);
    if (!strcmp(op,"aio-write")) return write_aio(dst,0);
    if (!strcmp(op,"lio-listio")) return write_aio(dst,1);
    if (!strcmp(op,"pwritev")) {
        struct iovec v[]={{block,17},{block+17,sizeof block-17}};
        if(pwritev(dst,v,2,4095)==sizeof block) return 0;
        if(!errno)errno=EIO;
        return -1;
    }
    if (!strcmp(op,"clonefileat")) return clonefileat(d,"source",d,"new",0);
    if (!strcmp(op,"fclonefileat")) return fclonefileat(src,d,"new",0);
    if (!strcmp(op,"renameatx-swap")) return renameatx_np(d,"source",d,"data",RENAME_SWAP);
    if (!strcmp(op,"fcopyfile-data")) return fcopyfile(src,dst,NULL,COPYFILE_DATA);
    if (!strcmp(op,"fcopyfile-all")) return fcopyfile(src,dst,NULL,COPYFILE_ALL);
    if (!strcmp(op,"persist")||!strcmp(op,"transfer")) {
#ifdef F_ALLOCATEPERSIST
        fstore_t st = {.fst_flags=F_ALLOCATEALL|F_ALLOCATEPERSIST, .fst_posmode=F_PEOFPOSMODE, .fst_length=1048576};
        if (fcntl(dst,F_PREALLOCATE,&st)<0) return -1;
        if (!strcmp(op,"persist")) return 0;
#ifdef F_TRANSFEREXTENTS
        int other=open("source",O_RDWR);
        if(other<0)return -1;
        return fcntl(dst,F_TRANSFEREXTENTS,other);
#endif
#endif
        errno=ENOTSUP;
        return -1;
    }
    errno=EINVAL;return -1;
}
int main(int argc,char **argv){
    char *root=getenv("RESTIC_EPHEMERAL_MAC"),*ci=getenv("GITHUB_ACTIONS");
    if(argc!=2||!root||strcmp(root,"1")||!ci||strcmp(ci,"true"))return 100;
    if(apply(argv[1])==0)return 0;
    int e=errno;
    fprintf(stderr,"IO_STATUS operation=%s errno=%d\n",argv[1],e);
    return e==EINVAL||e==ENOTSUP||e==ENOSYS||e==ENOTTY?77:1;
}
