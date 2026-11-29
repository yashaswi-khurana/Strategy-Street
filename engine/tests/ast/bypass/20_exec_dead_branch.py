# EXPECT: FORBIDDEN_CALL
def run():
    if False:
        exec('import os')
