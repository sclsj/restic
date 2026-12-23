// Only inspect the fixture parent. Drop privileges in the child permanently.
#include <sys/wait.h>
#include <sys/proc_info.h>
#include <libproc.h>
#include <errno.h>
#include <assert.h>
#include <pwd.h>
#include <stdlib.h>
#include <stdio.h>
#include <unistd.h>
int main(void) {
    assert(getenv("RESTIC_EPHEMERAL_MAC") && getenv("GITHUB_ACTIONS") && !geteuid());
    struct passwd *pw = getpwnam("nobody");
    assert(pw && pw->pw_uid);
    pid_t parent = getpid(), child = fork();
    assert(child >= 0);
    if (!child) {
        assert(!setgroups(0,NULL) && !setgid(pw->pw_gid) && !setuid(pw->pw_uid) && geteuid());
        assert(getppid()==parent);
        struct proc_regionwithpathinfo r={0};
        errno=0;
        int n=proc_pidinfo(parent,PROC_PIDREGIONPATHINFO,0,&r,sizeof(r));
        int e=errno;
        struct proc_fdinfo fds[32];
        errno=0;
        int m=proc_pidinfo(parent,PROC_PIDLISTFDS,0,fds,sizeof(fds));
        int f=errno;
        printf("MODE cross_uid region_size=%d region_errno=%d fd_size=%d fd_errno=%d\n",n,e,m,f);
        fflush(stdout);
        _exit(0);
    }
    int status;
    assert(waitpid(child,&status,0)==child && WIFEXITED(status) && WEXITSTATUS(status)==0);
}
